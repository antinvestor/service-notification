package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// PayloadKeyInteractive is the notification payload key of an interactive message spec.
// It is honoured only for notifications sent without a WhatsApp template.
const PayloadKeyInteractive = "whatsapp_interactive"

// Interactive message types.
const (
	InteractiveButton = "button"
	InteractiveList   = "list"
)

// Meta Cloud API limits for interactive messages (characters).
const (
	maxButtons           = 3
	maxButtonTitle       = 20
	maxButtonID          = 256
	maxListRows          = 10
	maxListSections      = 10
	maxRowTitle          = 24
	maxRowDescription    = 72
	maxRowID             = 200
	maxSectionTitle      = 24
	maxListButtonLabel   = 20
	maxInteractiveBody   = 1024
	maxInteractiveHeader = 60
	maxInteractiveFooter = 60
	ellipsis             = "…"
)

// InteractiveSpec is payload.whatsapp_interactive.
type InteractiveSpec struct {
	Type     string                   `json:"type"`
	Header   string                   `json:"header,omitempty"`
	Body     string                   `json:"body"`
	Footer   string                   `json:"footer,omitempty"`
	Buttons  []InteractiveReplyButton `json:"buttons,omitempty"`
	Button   string                   `json:"button,omitempty"`
	Sections []InteractiveSection     `json:"sections,omitempty"`
}

// InteractiveReplyButton is one reply button.
type InteractiveReplyButton struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// InteractiveSection is one section of a list message.
type InteractiveSection struct {
	Title string           `json:"title,omitempty"`
	Rows  []InteractiveRow `json:"rows"`
}

// InteractiveRow is one selectable list row.
type InteractiveRow struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

// errInvalidInteractive marks a spec that cannot be sent; the text body is sent instead.
var errInvalidInteractive = errors.New("invalid whatsapp interactive spec")

// parseInteractive reads payload.whatsapp_interactive: a JSON object, or a string
// holding one. present is false when the key is absent or empty.
func parseInteractive(payload map[string]any) (spec InteractiveSpec, present bool, err error) {
	raw, ok := payload[PayloadKeyInteractive]
	if !ok || raw == nil {
		return spec, false, nil
	}
	var encoded []byte
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return spec, false, nil
		}
		encoded = []byte(v)
	case map[string]any:
		if encoded, err = json.Marshal(v); err != nil {
			return spec, true, fmt.Errorf("%w: %w", errInvalidInteractive, err)
		}
	default:
		return spec, true, fmt.Errorf("%w: expected an object, got %T", errInvalidInteractive, raw)
	}
	if err = json.Unmarshal(encoded, &spec); err != nil {
		return spec, true, fmt.Errorf("%w: %w", errInvalidInteractive, err)
	}
	return spec, true, nil
}

// buildInteractive validates spec against Meta's limits and returns the Cloud API
// "interactive" object. Over-long titles, descriptions, header and footer are cut with
// an ellipsis; anything that cannot be repaired (no body or a body over the limit, no
// or too many options, missing or duplicate or over-long ids, a list without a button
// label) is an error.
func buildInteractive(spec InteractiveSpec) (map[string]any, error) {
	body := strings.TrimSpace(spec.Body)
	if body == "" {
		return nil, fmt.Errorf("%w: body is required", errInvalidInteractive)
	}
	if utf8.RuneCountInString(body) > maxInteractiveBody {
		return nil, fmt.Errorf("%w: body is longer than %d characters", errInvalidInteractive, maxInteractiveBody)
	}

	out := map[string]any{"body": map[string]any{"text": body}}
	if header := strings.TrimSpace(spec.Header); header != "" {
		out["header"] = map[string]any{"type": "text", "text": truncateRunes(header, maxInteractiveHeader, ellipsis)}
	}
	if footer := strings.TrimSpace(spec.Footer); footer != "" {
		out["footer"] = map[string]any{"text": truncateRunes(footer, maxInteractiveFooter, ellipsis)}
	}

	switch strings.ToLower(strings.TrimSpace(spec.Type)) {
	case InteractiveButton:
		action, err := buttonAction(spec.Buttons)
		if err != nil {
			return nil, err
		}
		out["type"] = InteractiveButton
		out["action"] = action
	case InteractiveList:
		action, err := listAction(spec.Button, spec.Sections)
		if err != nil {
			return nil, err
		}
		out["type"] = InteractiveList
		out["action"] = action
	default:
		return nil, fmt.Errorf("%w: unknown type %q", errInvalidInteractive, spec.Type)
	}
	return out, nil
}

func buttonAction(buttons []InteractiveReplyButton) (map[string]any, error) {
	if len(buttons) == 0 || len(buttons) > maxButtons {
		return nil, fmt.Errorf("%w: a button message needs 1 to %d buttons, got %d", errInvalidInteractive, maxButtons, len(buttons))
	}
	ids := map[string]bool{}
	titles := map[string]bool{}
	out := make([]any, 0, len(buttons))
	for i, b := range buttons {
		id, err := optionID(b.ID, maxButtonID, ids)
		if err != nil {
			return nil, fmt.Errorf("button %d: %w", i, err)
		}
		title := truncateRunes(strings.TrimSpace(b.Title), maxButtonTitle, ellipsis)
		if title == "" {
			return nil, fmt.Errorf("%w: button %d has no title", errInvalidInteractive, i)
		}
		// Meta rejects buttons whose titles are equal; truncation can make them so.
		if titles[title] {
			return nil, fmt.Errorf("%w: button titles must be unique", errInvalidInteractive)
		}
		titles[title] = true
		out = append(out, map[string]any{"type": "reply", "reply": map[string]any{"id": id, "title": title}})
	}
	return map[string]any{"buttons": out}, nil
}

func listAction(button string, sections []InteractiveSection) (map[string]any, error) {
	label := truncateRunes(strings.TrimSpace(button), maxListButtonLabel, ellipsis)
	if label == "" {
		return nil, fmt.Errorf("%w: a list message needs a button label", errInvalidInteractive)
	}
	if len(sections) == 0 || len(sections) > maxListSections {
		return nil, fmt.Errorf("%w: a list message needs 1 to %d sections, got %d", errInvalidInteractive, maxListSections, len(sections))
	}
	ids := map[string]bool{}
	total := 0
	outSections := make([]any, 0, len(sections))
	for si, section := range sections {
		if len(section.Rows) == 0 {
			return nil, fmt.Errorf("%w: section %d has no rows", errInvalidInteractive, si)
		}
		total += len(section.Rows)
		if total > maxListRows {
			return nil, fmt.Errorf("%w: a list message has at most %d rows", errInvalidInteractive, maxListRows)
		}
		title := truncateRunes(strings.TrimSpace(section.Title), maxSectionTitle, ellipsis)
		if title == "" && len(sections) > 1 {
			return nil, fmt.Errorf("%w: section %d needs a title when there are several sections", errInvalidInteractive, si)
		}
		rows := make([]any, 0, len(section.Rows))
		for ri, row := range section.Rows {
			id, err := optionID(row.ID, maxRowID, ids)
			if err != nil {
				return nil, fmt.Errorf("section %d row %d: %w", si, ri, err)
			}
			rowTitle := truncateRunes(strings.TrimSpace(row.Title), maxRowTitle, ellipsis)
			if rowTitle == "" {
				return nil, fmt.Errorf("%w: section %d row %d has no title", errInvalidInteractive, si, ri)
			}
			out := map[string]any{"id": id, "title": rowTitle}
			if desc := strings.TrimSpace(row.Description); desc != "" {
				out["description"] = truncateRunes(desc, maxRowDescription, ellipsis)
			}
			rows = append(rows, out)
		}
		outSection := map[string]any{"rows": rows}
		if title != "" {
			outSection["title"] = title
		}
		outSections = append(outSections, outSection)
	}
	return map[string]any{"button": label, "sections": outSections}, nil
}

// optionID checks a reply id: present, within limit (ids are matched by the consumer,
// so they are never truncated) and unique within the message.
func optionID(id string, limit int, seen map[string]bool) (string, error) {
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return "", fmt.Errorf("%w: id is required", errInvalidInteractive)
	case utf8.RuneCountInString(id) > limit:
		return "", fmt.Errorf("%w: id is longer than %d characters", errInvalidInteractive, limit)
	case seen[id]:
		return "", fmt.Errorf("%w: duplicate id %q", errInvalidInteractive, id)
	}
	seen[id] = true
	return id, nil
}

// truncateRunes cuts s to at most limit characters, ending with suffix when cut. With a
// suffix (a label shown to people) the cut moves back to a word boundary when one is in
// the second half of the kept text, so words are not split.
func truncateRunes(s string, limit int, suffix string) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	keep := limit - utf8.RuneCountInString(suffix)
	if keep < 0 {
		keep = 0
	}
	runes := []rune(s)
	kept := runes[:keep]
	if suffix != "" && keep > 0 && !unicode.IsSpace(runes[keep]) {
		for i := len(kept) - 1; i >= keep/2; i-- {
			if unicode.IsSpace(kept[i]) {
				kept = kept[:i]
				break
			}
		}
	}
	return strings.TrimRightFunc(string(kept), unicode.IsSpace) + suffix
}
