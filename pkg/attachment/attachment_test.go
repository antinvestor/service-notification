package attachment

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

const sampleICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Stawi//ATS//EN\r\nCALSCALE:GREGORIAN\r\n" +
	"METHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:iv1@stawi-ats\r\nDTSTAMP:20261129T080000Z\r\n" +
	"DTSTART:20261201T090000Z\r\nDTEND:20261201T093000Z\r\nSUMMARY:Interview: Go Engineer\r\n" +
	"ORGANIZER:mailto:noreply@stawi.local\r\nSTATUS:CONFIRMED\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

var (
	publishICS  = strings.Replace(sampleICS, "METHOD:REQUEST", "METHOD:PUBLISH", 1)
	cancelICS   = strings.Replace(sampleICS, "METHOD:REQUEST", "METHOD:CANCEL", 1)
	noMethodICS = strings.Replace(sampleICS, "METHOD:REQUEST\r\n", "", 1)
)

func TestPrepare(t *testing.T) {
	big := bytes.Repeat([]byte("a"), DefaultLimits.MaxBytes+1)
	maxed := bytes.Repeat([]byte("a"), DefaultLimits.MaxBytes)

	tests := []struct {
		name    string
		in      []Attachment
		wantErr bool
		wantCT  []string
	}{
		{name: "none", in: nil},
		{
			name:   "calendar invite keeps method parameter",
			in:     []Attachment{{Filename: "invite.ics", ContentType: "text/calendar; method=REQUEST", Data: []byte(sampleICS)}},
			wantCT: []string{"text/calendar; method=REQUEST"},
		},
		{
			name:   "calendar method comes from the calendar when the content type has none",
			in:     []Attachment{{Filename: "invite.ics", ContentType: "text/calendar", Data: []byte(sampleICS)}},
			wantCT: []string{"text/calendar; method=REQUEST"},
		},
		{
			name: "calendar charset is dropped (iCalendar is UTF-8)",
			in: []Attachment{{Filename: "invite.ics", ContentType: "text/calendar; charset=utf-8; method=request",
				Data: []byte(sampleICS)}},
			wantCT: []string{"text/calendar; method=REQUEST"},
		},
		{
			name:   "publish is allowed",
			in:     []Attachment{{Filename: "e.ics", ContentType: "text/calendar", Data: []byte(publishICS)}},
			wantCT: []string{"text/calendar; method=PUBLISH"},
		},
		{
			name:   "application/ics keeps its type",
			in:     []Attachment{{Filename: "invite.ics", ContentType: "application/ics", Data: []byte(sampleICS)}},
			wantCT: []string{"application/ics"},
		},
		{name: "calendar cancel is refused", in: []Attachment{{Filename: "c.ics", ContentType: "text/calendar", Data: []byte(cancelICS)}}, wantErr: true},
		{name: "calendar cancel is refused as application/ics", in: []Attachment{{Filename: "c.ics", ContentType: "application/ics", Data: []byte(cancelICS)}}, wantErr: true},
		{name: "calendar without a method is refused", in: []Attachment{{Filename: "c.ics", ContentType: "text/calendar", Data: []byte(noMethodICS)}}, wantErr: true},
		{name: "method parameter must match the calendar", in: []Attachment{{Filename: "c.ics", ContentType: "text/calendar; method=PUBLISH", Data: []byte(sampleICS)}}, wantErr: true},
		{name: "cancel method parameter is refused", in: []Attachment{{Filename: "c.ics", ContentType: "text/calendar; method=CANCEL", Data: []byte(cancelICS)}}, wantErr: true},
		{name: "calendar type without a calendar", in: []Attachment{{Filename: "c.ics", ContentType: "text/calendar", Data: []byte("METHOD:REQUEST")}}, wantErr: true},
		{
			name:   "content type is canonicalised",
			in:     []Attachment{{Filename: "a.pdf", ContentType: " Application/PDF ", Data: []byte("%PDF")}},
			wantCT: []string{"application/pdf"},
		},
		{
			name:   "exactly the per-attachment limit is accepted",
			in:     []Attachment{{Filename: "a.txt", ContentType: "text/plain", Data: maxed}},
			wantCT: []string{"text/plain"},
		},
		{name: "over the per-attachment limit", in: []Attachment{{Filename: "a.txt", ContentType: "text/plain", Data: big}}, wantErr: true},
		{name: "empty data", in: []Attachment{{Filename: "a.txt", ContentType: "text/plain"}}, wantErr: true},
		{name: "missing filename", in: []Attachment{{ContentType: "text/plain", Data: []byte("x")}}, wantErr: true},
		{name: "path in filename", in: []Attachment{{Filename: "../etc/passwd", ContentType: "text/plain", Data: []byte("x")}}, wantErr: true},
		{name: "backslash path in filename", in: []Attachment{{Filename: `..\a.txt`, ContentType: "text/plain", Data: []byte("x")}}, wantErr: true},
		{name: "header injection in filename", in: []Attachment{{Filename: "a.txt\r\nBcc: x@y", ContentType: "text/plain", Data: []byte("x")}}, wantErr: true},
		{name: "overlong filename", in: []Attachment{{Filename: strings.Repeat("a", 256), ContentType: "text/plain", Data: []byte("x")}}, wantErr: true},
		{name: "content type not allowed", in: []Attachment{{Filename: "a.exe", ContentType: "application/x-msdownload", Data: []byte("MZ")}}, wantErr: true},
		{name: "html not allowed as attachment", in: []Attachment{{Filename: "a.html", ContentType: "text/html", Data: []byte("<p>")}}, wantErr: true},
		{name: "unparseable content type", in: []Attachment{{Filename: "a.txt", ContentType: "text/plain; ;=", Data: []byte("x")}}, wantErr: true},
		{name: "missing content type", in: []Attachment{{Filename: "a.txt", Data: []byte("x")}}, wantErr: true},
		{
			name:   "inline image with content id",
			in:     []Attachment{{Filename: "logo.png", ContentType: "image/png", Data: []byte{0x89, 'P'}, Inline: true, ContentID: "logo@stawi"}},
			wantCT: []string{"image/png"},
		},
		{name: "inline without content id", in: []Attachment{{Filename: "logo.png", ContentType: "image/png", Data: []byte{1}, Inline: true}}, wantErr: true},
		{name: "content id with header characters", in: []Attachment{{Filename: "logo.png", ContentType: "image/png", Data: []byte{1}, Inline: true, ContentID: "a>\r\nX: y"}}, wantErr: true},
		{name: "content id without inline", in: []Attachment{{Filename: "logo.png", ContentType: "image/png", Data: []byte{1}, ContentID: "logo"}}, wantErr: true},
		{
			name: "duplicate filenames",
			in: []Attachment{
				{Filename: "a.txt", ContentType: "text/plain", Data: []byte("1")},
				{Filename: "a.txt", ContentType: "text/plain", Data: []byte("2")},
			},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Prepare(tc.in, DefaultLimits)
			if tc.wantErr {
				require.Error(t, err)
				require.ErrorIs(t, err, ErrInvalid)
				return
			}
			require.NoError(t, err)
			require.Len(t, got, len(tc.wantCT))
			for i, a := range got {
				require.Equal(t, tc.wantCT[i], a.ContentType)
			}
		})
	}
}

func TestPrepareCountAndTotalLimits(t *testing.T) {
	limits := Limits{MaxCount: 2, MaxBytes: 10, MaxTotalBytes: 15}
	one := func(name string, n int) Attachment {
		return Attachment{Filename: name, ContentType: "text/plain", Data: bytes.Repeat([]byte("x"), n)}
	}

	_, err := Prepare([]Attachment{one("a", 8), one("b", 7)}, limits)
	require.NoError(t, err, "total exactly at the limit is accepted")

	_, err = Prepare([]Attachment{one("a", 8), one("b", 8)}, limits)
	require.ErrorIs(t, err, ErrInvalid, "total over the limit")

	_, err = Prepare([]Attachment{one("a", 1), one("b", 1), one("c", 1)}, limits)
	require.ErrorIs(t, err, ErrInvalid, "too many attachments")
}

func TestPrepareDoesNotMutateInput(t *testing.T) {
	in := []Attachment{{Filename: "a.pdf", ContentType: "Application/PDF", Data: []byte("x")}}
	_, err := Prepare(in, DefaultLimits)
	require.NoError(t, err)
	require.Equal(t, "Application/PDF", in[0].ContentType)
}

// Attachments ride the integration queue inside one message, and NATS rejects messages
// over its default 1 MiB max_payload. A notification carrying the most the limits allow,
// with generous rendered bodies, must still fit.
func TestDefaultLimitsFitTheQueue(t *testing.T) {
	ics := sampleICS + strings.Repeat("X", DefaultLimits.MaxTotalBytes-len(sampleICS))
	payload, err := structpb.NewStruct(map[string]any{PayloadKeyICS: ics, "job_title": strings.Repeat("j", 256)})
	require.NoError(t, err)
	extras, err := structpb.NewStruct(map[string]any{
		"subject": strings.Repeat("s", 998),
		"html":    strings.Repeat("h", 64*1024),
		"text":    strings.Repeat("t", 32*1024),
	})
	require.NoError(t, err)
	n := &notificationv1.Notification{
		Id: strings.Repeat("i", 40), Type: "email", Template: strings.Repeat("t", 100), Data: strings.Repeat("d", 32*1024),
		Source:    &commonv1.ContactLink{ProfileId: strings.Repeat("p", 40), ContactId: strings.Repeat("c", 40), Detail: strings.Repeat("e", 254)},
		Recipient: &commonv1.ContactLink{ProfileId: strings.Repeat("p", 40), ContactId: strings.Repeat("c", 40), Detail: strings.Repeat("e", 254)},
		Payload:   payload, Extras: extras,
	}
	wire, err := proto.Marshal(n)
	require.NoError(t, err)
	require.Less(t, len(wire), 1024*1024, "worst-case notification is %d bytes", len(wire))
}

func TestFromPayload(t *testing.T) {
	tests := []struct {
		name    string
		payload map[string]any
		want    []Attachment
	}{
		{name: "nil payload", payload: nil},
		{name: "no ics key", payload: map[string]any{"job_title": "x"}},
		{name: "empty ics", payload: map[string]any{"ics": ""}},
		{name: "blank ics", payload: map[string]any{"ics": "  \r\n"}},
		{name: "ics not a string", payload: map[string]any{"ics": 12.0}},
		{name: "ics without a calendar", payload: map[string]any{"ics": "hello"}},
		{
			name:    "ics request",
			payload: map[string]any{"ics": sampleICS},
			want:    []Attachment{{Filename: CompatICSFilename, ContentType: "text/calendar; method=REQUEST", Data: []byte(sampleICS)}},
		},
		{
			name:    "ics publish",
			payload: map[string]any{"ics": publishICS},
			want:    []Attachment{{Filename: CompatICSFilename, ContentType: "text/calendar; method=PUBLISH", Data: []byte(publishICS)}},
		},
		{name: "ics cancel is not sent", payload: map[string]any{"ics": cancelICS}},
		{name: "ics with a non-iTIP method is not sent", payload: map[string]any{"ics": strings.Replace(sampleICS, "METHOD:REQUEST", "METHOD:X-PROPOSE", 1)}},
		{name: "ics without method is not sent", payload: map[string]any{"ics": noMethodICS}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, FromPayload(tc.payload))
		})
	}
}

func TestCalendarMethod(t *testing.T) {
	require.Equal(t, "REQUEST", Attachment{ContentType: "text/calendar; method=REQUEST"}.CalendarMethod())
	require.Equal(t, "REQUEST", Attachment{ContentType: "text/calendar; METHOD=request"}.CalendarMethod())
	require.Equal(t, "", Attachment{ContentType: "text/calendar"}.CalendarMethod())
	require.Equal(t, "", Attachment{ContentType: "application/pdf"}.CalendarMethod())
	require.True(t, Attachment{ContentType: "text/calendar"}.IsCalendar())
	require.True(t, Attachment{ContentType: "application/ics"}.IsCalendar())
	require.False(t, Attachment{ContentType: "text/plain"}.IsCalendar())
}

func TestWithAttendee(t *testing.T) {
	t.Run("adds an attendee before END:VEVENT", func(t *testing.T) {
		out, ok := WithAttendee([]byte(sampleICS), "jane@example.com", "Jane Doe")
		require.True(t, ok)
		s := unfoldCRLF(out)
		require.Contains(t, s, "ATTENDEE;CN=\"Jane Doe\";ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:jane@example.com\r\nEND:VEVENT\r\n")
		require.Equal(t, 1, strings.Count(s, "ATTENDEE"))
		require.Equal(t, sampleICS, strings.Replace(s, "ATTENDEE;CN=\"Jane Doe\";ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:jane@example.com\r\n", "", 1))
	})
	t.Run("without a name", func(t *testing.T) {
		out, ok := WithAttendee([]byte(sampleICS), "jane@example.com", "")
		require.True(t, ok)
		require.Contains(t, unfoldCRLF(out), "\r\nATTENDEE;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:jane@example.com\r\nEND:VEVENT")
	})
	t.Run("name is escaped per RFC 6868 and control characters are dropped", func(t *testing.T) {
		out, ok := WithAttendee([]byte(sampleICS), "jane@example.com", "Ja\"ne^\r\nX:y")
		require.True(t, ok)
		require.Contains(t, unfoldCRLF(out), "ATTENDEE;CN=\"Ja^'ne^^X:y\";")
	})
	t.Run("long lines are folded at 75 octets", func(t *testing.T) {
		out, ok := WithAttendee([]byte(sampleICS), "a.very.long.mailbox.name.for.folding@subdomain.example.com", "Someone With A Long Name")
		require.True(t, ok)
		for _, line := range strings.Split(string(out), "\r\n") {
			require.LessOrEqual(t, len(line), 75, line)
		}
		unfolded := unfoldCRLF(out)
		require.Contains(t, unfolded, "RSVP=TRUE:mailto:a.very.long.mailbox.name.for.folding@subdomain.example.com\r\nEND:VEVENT")
	})
	t.Run("a folded line that reads END:VEVENT is not the end of the event", func(t *testing.T) {
		ics := strings.Replace(sampleICS, "SUMMARY:Interview: Go Engineer\r\n",
			"SUMMARY:Interview: Go Engineer\r\nDESCRIPTION:Bring notes\r\n END:VEVENT\r\n", 1)
		out, ok := WithAttendee([]byte(ics), "jane@example.com", "")
		require.True(t, ok)
		require.Contains(t, unfoldCRLF(out), "DESCRIPTION:Bring notesEND:VEVENT\r\nORGANIZER:")
		require.Contains(t, unfoldCRLF(out), "mailto:jane@example.com\r\nEND:VEVENT\r\nEND:VCALENDAR")
	})
	t.Run("LF-only calendars keep their line endings", func(t *testing.T) {
		lf := strings.ReplaceAll(sampleICS, "\r\n", "\n")
		out, ok := WithAttendee([]byte(lf), "jane@example.com", "")
		require.True(t, ok)
		require.NotContains(t, string(out), "\r")
		require.Contains(t, strings.ReplaceAll(string(out), "\n ", ""), "mailto:jane@example.com\nEND:VEVENT\n")
	})

	unchanged := []struct {
		name  string
		ics   string
		email string
	}{
		{"existing attendee", strings.Replace(sampleICS, "STATUS:", "ATTENDEE:mailto:bob@example.com\r\nSTATUS:", 1), "jane@example.com"},
		{"existing attendee lower case", strings.Replace(sampleICS, "STATUS:", "attendee;CN=Bob:mailto:bob@example.com\r\nSTATUS:", 1), "jane@example.com"},
		{"two events", strings.Replace(sampleICS, "END:VCALENDAR", "BEGIN:VEVENT\r\nUID:2\r\nEND:VEVENT\r\nEND:VCALENDAR", 1), "jane@example.com"},
		{"no event", "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nEND:VCALENDAR\r\n", "jane@example.com"},
		{"not a request", strings.Replace(sampleICS, "METHOD:REQUEST", "METHOD:PUBLISH", 1), "jane@example.com"},
		{"no method", strings.Replace(sampleICS, "METHOD:REQUEST\r\n", "", 1), "jane@example.com"},
		{"invalid email", sampleICS, "not-an-email"},
		{"email with header characters", sampleICS, "jane@example.com\r\nATTENDEE:mailto:x@y"},
		{"email with parameter characters", sampleICS, "ja;ne@example.com"},
		{"empty email", sampleICS, ""},
		{"organizer is the recipient", sampleICS, "noreply@stawi.local"},
		{"organizer is the recipient case-insensitively", sampleICS, "NoReply@Stawi.Local"},
	}
	for _, tc := range unchanged {
		t.Run("unchanged: "+tc.name, func(t *testing.T) {
			out, ok := WithAttendee([]byte(tc.ics), tc.email, "Jane")
			require.False(t, ok)
			require.Equal(t, tc.ics, string(out))
		})
	}
}

func TestErrInvalidIsSentinel(t *testing.T) {
	_, err := Prepare([]Attachment{{Filename: "a"}}, DefaultLimits)
	require.True(t, errors.Is(err, ErrInvalid))
}

func unfoldCRLF(b []byte) string {
	return strings.ReplaceAll(string(b), "\r\n ", "")
}

func TestFoldKeepsUTF8Intact(t *testing.T) {
	out, ok := WithAttendee([]byte(sampleICS), "jane@example.com", strings.Repeat("Ñ", 60))
	require.True(t, ok)
	for _, line := range strings.Split(string(out), "\r\n") {
		require.LessOrEqual(t, len(line), 75)
		require.True(t, utf8.ValidString(line), line)
	}
	require.Contains(t, unfoldCRLF(out), `CN="`+strings.Repeat("Ñ", 60)+`"`)
}

func TestWithOrganizer(t *testing.T) {
	t.Run("replaces a spoofed organizer with the sender", func(t *testing.T) {
		spoofed := strings.Replace(sampleICS, "ORGANIZER:mailto:noreply@stawi.local",
			"ORGANIZER;CN=\"PayPal Security\";SENT-BY=\"mailto:x@evil.example\":mailto:service@pa\r\n ypal.com", 1)
		out, ok := WithOrganizer([]byte(spoofed), "support@stawi.org", "Stawi")
		require.True(t, ok)
		s := unfoldCRLF(out)
		require.Contains(t, s, "\r\nORGANIZER;CN=\"Stawi\":mailto:support@stawi.org\r\nSTATUS:CONFIRMED")
		require.NotContains(t, s, "paypal")
		require.NotContains(t, s, "PayPal")
		require.Equal(t, 1, strings.Count(s, "ORGANIZER"))
	})
	t.Run("without a name", func(t *testing.T) {
		out, ok := WithOrganizer([]byte(sampleICS), "support@stawi.org", "")
		require.True(t, ok)
		require.Contains(t, unfoldCRLF(out), "\r\nORGANIZER:mailto:support@stawi.org\r\n")
	})
	t.Run("adds a missing organizer to the event", func(t *testing.T) {
		missing := strings.Replace(sampleICS, "ORGANIZER:mailto:noreply@stawi.local\r\n", "", 1)
		out, ok := WithOrganizer([]byte(missing), "support@stawi.org", "")
		require.True(t, ok)
		require.Contains(t, unfoldCRLF(out), "ORGANIZER:mailto:support@stawi.org\r\nEND:VEVENT")
	})
	t.Run("lower-case property names are replaced too", func(t *testing.T) {
		lower := strings.Replace(sampleICS, "ORGANIZER:", "organizer:", 1)
		out, ok := WithOrganizer([]byte(lower), "support@stawi.org", "")
		require.True(t, ok)
		require.NotContains(t, string(out), "noreply@stawi.local")
	})
	for _, email := range []string{"", "not-an-email", "a@b.c\r\nATTENDEE:mailto:x@y", "a;b@example.com"} {
		t.Run("refuses sender "+strconv.Quote(email), func(t *testing.T) {
			out, ok := WithOrganizer([]byte(sampleICS), email, "")
			require.False(t, ok)
			require.Equal(t, sampleICS, string(out))
		})
	}
	t.Run("refuses a calendar without an event", func(t *testing.T) {
		ics := "BEGIN:VCALENDAR\r\nMETHOD:PUBLISH\r\nEND:VCALENDAR\r\n"
		_, ok := WithOrganizer([]byte(ics), "support@stawi.org", "")
		require.False(t, ok)
	})
}

func TestNormalizeNewlines(t *testing.T) {
	require.Equal(t, "A\r\nB\r\nC\r\nD\r\n", string(NormalizeNewlines([]byte("A\nB\r\nC\rD\n"))))
	require.Equal(t, sampleICS, string(NormalizeNewlines([]byte(sampleICS))), "CRLF input is unchanged")
	require.Equal(t, "A\r\n B\r\n", string(NormalizeNewlines([]byte("A\n B\n"))), "folding survives")
}
