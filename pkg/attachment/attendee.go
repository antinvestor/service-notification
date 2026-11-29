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

	// Physical lines: a continuation line starts with whitespace, so leading whitespace is
	// kept and " END:VEVENT" inside a folded value does not match.
	physical := strings.Split(text, newline)
	for i, l := range physical {
		if strings.EqualFold(strings.TrimRight(l, " \t\r"), "END:VEVENT") {
			out := make([]string, 0, len(physical)+1)
			out = append(out, physical[:i]...)
			out = append(out, fold(property, newline))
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

// sanitizeCommonName drops what a quoted iCalendar parameter value cannot hold.
func sanitizeCommonName(name string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '"' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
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
