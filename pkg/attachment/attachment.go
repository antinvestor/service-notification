// Package attachment validates the files a notification carries and adapts calendar
// invites for delivery by email.
package attachment

import (
	"errors"
	"fmt"
	"mime"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalid marks an attachment set that must not be sent. It is a permanent failure:
// retrying the same notification cannot make it valid.
var ErrInvalid = errors.New("invalid attachment")

// CompatICSFilename is the name given to a calendar taken from the legacy "ics"
// template variable.
const CompatICSFilename = "invite.ics"

// PayloadKeyICS is the template variable that older clients use to pass an iCalendar
// object, before notifications had attachments.
const PayloadKeyICS = "ics"

const (
	maxFilenameBytes = 255
	mediaTypeCal     = "text/calendar"
	mediaTypeICS     = "application/ics"
)

// Attachment is one file attached to a notification.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
	// Inline attachments are embedded in the message (referenced from HTML as
	// cid:ContentID) instead of offered as a download.
	Inline    bool
	ContentID string
}

// Limits bound what one notification may carry.
type Limits struct {
	MaxCount      int
	MaxBytes      int
	MaxTotalBytes int
}

// DefaultLimits keep a notification, attachments and rendered bodies together, inside a
// single integration queue message: NATS rejects messages over its default 1 MiB
// max_payload.
var DefaultLimits = Limits{
	MaxCount:      5,
	MaxBytes:      512 * 1024,
	MaxTotalBytes: 768 * 1024,
}

// allowedParams lists, per media type, the parameters kept on the canonical content
// type. Media types missing here are not accepted.
var allowedParams = map[string][]string{
	mediaTypeCal:      {"method"}, // iCalendar is always UTF-8 (RFC 5545 3.1.4)
	mediaTypeICS:      nil,
	"text/plain":      {"charset"},
	"text/csv":        {"charset"},
	"application/pdf": nil,
	"image/png":       nil,
	"image/jpeg":      nil,
	"image/gif":       nil,
}

// calendarMethods are the iTIP methods a notification may send: an invitation, or a
// published event. CANCEL, REPLY and the rest act on events the recipient already has,
// which a notification must not be able to do.
var calendarMethods = map[string]bool{"PUBLISH": true, "REQUEST": true}

var contentIDPattern = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,128}$`)

// Prepare validates attachments against limits and returns copies with canonical
// content types. Every failure wraps ErrInvalid.
func Prepare(attachments []Attachment, limits Limits) ([]Attachment, error) {
	if len(attachments) == 0 {
		return nil, nil
	}
	if len(attachments) > limits.MaxCount {
		return nil, fmt.Errorf("%w: %d attachments, at most %d allowed", ErrInvalid, len(attachments), limits.MaxCount)
	}

	out := make([]Attachment, 0, len(attachments))
	names := make(map[string]bool, len(attachments))
	total := 0
	for i, a := range attachments {
		if err := validateFilename(a.Filename); err != nil {
			return nil, fmt.Errorf("%w: attachment %d: %w", ErrInvalid, i, err)
		}
		if names[a.Filename] {
			return nil, fmt.Errorf("%w: attachment %d: duplicate filename %q", ErrInvalid, i, a.Filename)
		}
		names[a.Filename] = true

		if len(a.Data) == 0 {
			return nil, fmt.Errorf("%w: %s: empty", ErrInvalid, a.Filename)
		}
		if len(a.Data) > limits.MaxBytes {
			return nil, fmt.Errorf("%w: %s: %d bytes, at most %d allowed", ErrInvalid, a.Filename, len(a.Data), limits.MaxBytes)
		}
		total += len(a.Data)
		if total > limits.MaxTotalBytes {
			return nil, fmt.Errorf("%w: attachments total over %d bytes", ErrInvalid, limits.MaxTotalBytes)
		}

		contentType, err := canonicalContentType(a.ContentType, a.Data)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, a.Filename, err)
		}

		switch {
		case a.Inline && !contentIDPattern.MatchString(a.ContentID):
			return nil, fmt.Errorf("%w: %s: inline attachments need a content id of letters, digits and ._@+-", ErrInvalid, a.Filename)
		case !a.Inline && a.ContentID != "":
			return nil, fmt.Errorf("%w: %s: content id is only for inline attachments", ErrInvalid, a.Filename)
		}

		a.ContentType = contentType
		out = append(out, a)
	}
	return out, nil
}

func validateFilename(name string) error {
	switch {
	case name == "":
		return errors.New("filename is required")
	case len(name) > maxFilenameBytes:
		return fmt.Errorf("filename longer than %d bytes", maxFilenameBytes)
	case !utf8.ValidString(name):
		return errors.New("filename is not valid UTF-8")
	case name == "." || name == "..", strings.ContainsAny(name, `/\`):
		return fmt.Errorf("filename %q must not be a path", name)
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return errors.New("filename has control characters")
	}
	return nil
}

func canonicalContentType(raw string, data []byte) (string, error) {
	mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("content type %q: %w", raw, err)
	}
	keep, ok := allowedParams[mediaType]
	if !ok {
		return "", fmt.Errorf("content type %q is not allowed", mediaType)
	}
	canonical := map[string]string{}
	for _, key := range keep {
		if v, present := params[key]; present && v != "" {
			canonical[key] = v
		}
	}

	if mediaType == mediaTypeCal || mediaType == mediaTypeICS {
		method, calErr := calendarMethod(data)
		if calErr != nil {
			return "", calErr
		}
		if declared, present := canonical["method"]; present && !strings.EqualFold(declared, method) {
			return "", fmt.Errorf("content type method %q does not match the calendar's METHOD %q", declared, method)
		}
		if mediaType == mediaTypeCal {
			canonical["method"] = method
		}
	}

	formatted := mime.FormatMediaType(mediaType, canonical)
	if formatted == "" {
		return "", fmt.Errorf("content type %q cannot be formatted", raw)
	}
	return formatted, nil
}

// calendarMethod returns the METHOD of an iCalendar object, which must be one a
// notification may send.
func calendarMethod(data []byte) (string, error) {
	lines := unfold(string(data))
	if !hasLine(lines, "BEGIN:VCALENDAR") {
		return "", errors.New("calendar content is not an iCalendar object")
	}
	method := strings.ToUpper(propertyValue(lines, "METHOD"))
	if !calendarMethods[method] {
		return "", fmt.Errorf("calendar METHOD %q is not allowed: only REQUEST and PUBLISH", method)
	}
	return method, nil
}

// IsCalendar reports whether the attachment is an iCalendar object.
func (a Attachment) IsCalendar() bool {
	mediaType, _, err := mime.ParseMediaType(a.ContentType)
	return err == nil && (mediaType == mediaTypeCal || mediaType == mediaTypeICS)
}

// CalendarMethod returns the iTIP method of a text/calendar attachment's content type
// (REQUEST, CANCEL, ...), or "" when it has none.
func (a Attachment) CalendarMethod() string {
	mediaType, params, err := mime.ParseMediaType(a.ContentType)
	if err != nil || mediaType != mediaTypeCal {
		return ""
	}
	return strings.ToUpper(params["method"])
}

// FromPayload returns the calendar a legacy client passed as the "ics" template
// variable, as an attachment, or nil when there is none or it is not a REQUEST or
// PUBLISH calendar.
func FromPayload(payload map[string]any) []Attachment {
	raw, ok := payload[PayloadKeyICS].(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	method, err := calendarMethod([]byte(raw))
	if err != nil {
		return nil
	}
	return []Attachment{{
		Filename:    CompatICSFilename,
		ContentType: mime.FormatMediaType(mediaTypeCal, map[string]string{"method": method}),
		Data:        []byte(raw),
	}}
}

// unfold splits an iCalendar object into its logical content lines (RFC 5545 3.1).
func unfold(ics string) []string {
	s := strings.ReplaceAll(ics, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n ", "")
	s = strings.ReplaceAll(s, "\n\t", "")
	return strings.Split(s, "\n")
}

func hasLine(lines []string, want string) bool {
	return countLines(lines, want) > 0
}

func countLines(lines []string, want string) int {
	n := 0
	for _, l := range lines {
		if strings.EqualFold(strings.TrimSpace(l), want) {
			n++
		}
	}
	return n
}

// propertyName returns the name of a content line ("ATTENDEE" for
// "ATTENDEE;CN=x:mailto:y"), upper-cased.
func propertyName(line string) string {
	end := strings.IndexAny(line, ";:")
	if end < 0 {
		return ""
	}
	return strings.ToUpper(line[:end])
}

// propertyValue returns the value of the first property with the given name.
func propertyValue(lines []string, name string) string {
	for _, l := range lines {
		if propertyName(l) != name {
			continue
		}
		// The value follows the first colon outside a quoted parameter value.
		inQuote := false
		for i, r := range l {
			switch {
			case r == '"':
				inQuote = !inQuote
			case r == ':' && !inQuote:
				return strings.TrimSpace(l[i+1:])
			}
		}
	}
	return ""
}

// ExtraKeyTrusted marks, in the extras of a queued notification, that the notification
// service accepted its calendar and attachments from a trusted (internal or service)
// caller. Integrations ignore them on notifications without it.
const ExtraKeyTrusted = "attachments_trusted"

// Trusted reports whether queued notification extras carry ExtraKeyTrusted.
func Trusted(extras map[string]any) bool {
	v, ok := extras[ExtraKeyTrusted].(string)
	return ok && v == "true"
}
