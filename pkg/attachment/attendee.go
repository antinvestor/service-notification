package attachment

import (
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

const icsMaxLineOctets = 75

// WithAttendee adds the recipient as the ATTENDEE of a calendar invite that names none,
// so calendar clients offer to accept it. Clients building invites do not always know
// the recipient's address; the notification service resolves it.
//
// It changes only an unambiguous invite: METHOD:REQUEST, exactly one VEVENT, no
// ATTENDEE yet, and a recipient that is a plain address other than the organizer.
// Anything else is returned unchanged, with false.
func WithAttendee(ics []byte, email, name string) ([]byte, bool) {
	if !plainAddress(email) {
		return ics, false
	}
	text := string(ics)
	lines := unfold(text)
	if !strings.EqualFold(propertyValue(lines, "METHOD"), "REQUEST") ||
		countLines(lines, "BEGIN:VEVENT") != 1 || countLines(lines, "END:VEVENT") != 1 {
		return ics, false
	}
	for _, l := range lines {
		if propertyName(l) == "ATTENDEE" {
			return ics, false
		}
	}
	organizer := propertyValue(lines, "ORGANIZER")
	if len(organizer) > len("mailto:") && strings.EqualFold(organizer[:len("mailto:")], "mailto:") {
		organizer = organizer[len("mailto:"):]
	}
	if strings.EqualFold(organizer, email) {
		return ics, false
	}

	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	property := "ATTENDEE"
	if cn := sanitizeCommonName(name); cn != "" {
		property += `;CN="` + cn + `"`
	}
	property += ";ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:" + email

	return insertBeforeEndEvent(ics, text, newline, fold(property, newline))
}

// WithOrganizer makes the sender the ORGANIZER of a calendar, replacing whatever
// organizer the calendar names (with its CN and SENT-BY), so a calendar cannot claim to
// come from someone else. A calendar with no organizer gets one in its single event. It
// returns the calendar unchanged, with false, when the sender is not a plain address or
// the calendar has no event to hold it.
func WithOrganizer(ics []byte, email, name string) ([]byte, bool) {
	if !plainAddress(email) {
		return ics, false
	}
	text := string(ics)
	lines := unfold(text)
	events := countLines(lines, "BEGIN:VEVENT")
	if events == 0 {
		return ics, false
	}

	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	property := "ORGANIZER"
	if cn := sanitizeCommonName(name); cn != "" {
		property += `;CN="` + cn + `"`
	}
	property = fold(property+":mailto:"+email, newline)

	physical := strings.Split(text, newline)
	out := make([]string, 0, len(physical))
	replaced := false
	for i := 0; i < len(physical); i++ {
		if !isContinuation(physical[i]) && propertyName(physical[i]) == "ORGANIZER" {
			for i+1 < len(physical) && isContinuation(physical[i+1]) {
				i++
			}
			out = append(out, property)
			replaced = true
			continue
		}
		out = append(out, physical[i])
	}
	if replaced {
		return []byte(strings.Join(out, newline)), true
	}
	if events != 1 {
		return ics, false
	}
	return insertBeforeEndEvent(ics, text, newline, property)
}

func isContinuation(line string) bool {
	return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
}

// insertBeforeEndEvent inserts a content line before the END:VEVENT of text. Leading
// whitespace marks a continuation line, so " END:VEVENT" inside a folded value does not
// match.
func insertBeforeEndEvent(ics []byte, text, newline, line string) ([]byte, bool) {
	physical := strings.Split(text, newline)
	for i, l := range physical {
		if strings.EqualFold(strings.TrimRight(l, " \t\r"), "END:VEVENT") {
			out := make([]string, 0, len(physical)+1)
			out = append(out, physical[:i]...)
			out = append(out, line)
			out = append(out, physical[i:]...)
			return []byte(strings.Join(out, newline)), true
		}
	}
	return ics, false
}

// plainAddress accepts a bare addr-spec with nothing that could break out of an
// iCalendar value or parameter.
func plainAddress(email string) bool {
	if email == "" || strings.ContainsAny(email, "\r\n\t ;:,\"<>()\\") {
		return false
	}
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email
}

// sanitizeCommonName makes name a quoted iCalendar parameter value: ^ and " are escaped
// per RFC 6868, and control characters, which it cannot hold, are dropped.
func sanitizeCommonName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r == '^':
			b.WriteString("^^")
		case r == '"':
			b.WriteString("^'")
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// fold splits a content line into lines of at most 75 octets (RFC 5545 3.1), never
// inside a UTF-8 sequence.
func fold(line, newline string) string {
	var b strings.Builder
	limit := icsMaxLineOctets
	width := 0
	for _, r := range line {
		size := utf8.RuneLen(r)
		if width+size > limit {
			b.WriteString(newline + " ")
			width = 1
		}
		b.WriteRune(r)
		width += size
	}
	return b.String()
}

// NormalizeNewlines ends every line of an iCalendar object in CRLF (RFC 5545 3.1), so
// line-based edits see the same lines whatever mix of CRLF, LF and CR it arrived with.
func NormalizeNewlines(ics []byte) []byte {
	s := strings.ReplaceAll(string(ics), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return []byte(strings.ReplaceAll(s, "\n", "\r\n"))
}
