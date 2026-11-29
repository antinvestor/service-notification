package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/integrations/emailsmtp/config"
	"github.com/antinvestor/service-notification/apps/integrations/emailsmtp/service/smtptest"
	"github.com/antinvestor/service-notification/pkg/apperrors"
	"github.com/antinvestor/service-notification/pkg/attachment"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
)

const atsICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Stawi//ATS//EN\r\nCALSCALE:GREGORIAN\r\n" +
	"METHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:iv1@stawi-ats\r\nDTSTAMP:20261129T080000Z\r\n" +
	"DTSTART:20261201T090000Z\r\nDTEND:20261201T093000Z\r\nSUMMARY:Interview: Go Engineer\r\n" +
	"ORGANIZER:mailto:noreply@stawi.local\r\nSTATUS:CONFIRMED\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

// mimePart is one leaf of a parsed message.
type mimePart struct {
	path        string // media types of the enclosing multiparts, outermost first
	mediaType   string
	params      map[string]string
	disposition string
	filename    string
	contentID   string
	body        string
}

func parseMessage(t *testing.T, raw string) (*mail.Message, []mimePart) {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	require.NoError(t, err)
	parts := walkPart(t, "", msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"),
		msg.Header.Get("Content-Disposition"), msg.Header.Get("Content-Id"), msg.Body)
	return msg, parts
}

func walkPart(t *testing.T, path, contentType, encoding, disposition, contentID string, body io.Reader) []mimePart {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err, contentType)
	if strings.HasPrefix(mediaType, "multipart/") {
		mr := multipart.NewReader(body, params["boundary"])
		var out []mimePart
		for {
			p, perr := mr.NextRawPart()
			if errors.Is(perr, io.EOF) {
				return out
			}
			require.NoError(t, perr)
			out = append(out, walkPart(t, path+mediaType+">", p.Header.Get("Content-Type"),
				p.Header.Get("Content-Transfer-Encoding"), p.Header.Get("Content-Disposition"),
				p.Header.Get("Content-Id"), p)...)
		}
	}
	switch strings.ToLower(encoding) {
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	}
	data, err := io.ReadAll(body)
	require.NoError(t, err)
	part := mimePart{path: path, mediaType: mediaType, params: params, contentID: contentID, body: string(data)}
	if disposition != "" {
		d, dparams, derr := mime.ParseMediaType(disposition)
		require.NoError(t, derr)
		part.disposition, part.filename = d, dparams["filename"]
	}
	return []mimePart{part}
}

func findPart(parts []mimePart, mediaType, disposition string) *mimePart {
	for i := range parts {
		if parts[i].mediaType == mediaType && parts[i].disposition == disposition {
			return &parts[i]
		}
	}
	return nil
}

func renderMessage(t *testing.T, email outboundEmail) string {
	t.Helper()
	msg, err := buildMessage(email)
	require.NoError(t, err)
	var buf bytes.Buffer
	_, err = msg.WriteTo(&buf)
	require.NoError(t, err)
	return buf.String()
}

func TestBuildMessageCalendarInvite(t *testing.T) {
	raw := renderMessage(t, outboundEmail{
		messageID: "n1", from: "support@stawi.org", to: "jane@example.com", subject: "Interview",
		text: "See you then", html: "<p>See you then</p>",
		attachments: []attachment.Attachment{{Filename: "invite.ics", ContentType: "text/calendar; method=REQUEST", Data: []byte(atsICS)}},
	})
	msg, parts := parseMessage(t, raw)

	top, _, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/mixed", top)

	plain := findPart(parts, "text/plain", "")
	require.NotNil(t, plain)
	require.Equal(t, "multipart/mixed>multipart/alternative>", plain.path)
	require.Equal(t, "See you then", plain.body)
	html := findPart(parts, "text/html", "")
	require.NotNil(t, html)
	require.Equal(t, "multipart/mixed>multipart/alternative>", html.path)

	// The calendar alternative is what makes mail clients render an invite.
	cal := findPart(parts, "text/calendar", "")
	require.NotNil(t, cal, "calendar alternative part")
	require.Equal(t, "multipart/mixed>multipart/alternative>", cal.path)
	require.Equal(t, "REQUEST", cal.params["method"])
	require.Equal(t, atsICS, cal.body)
	require.Equal(t, "text/calendar", parts[2].mediaType, "the calendar is the last, preferred, alternative")

	att := findPart(parts, "application/ics", "attachment")
	require.NotNil(t, att, "invite.ics attachment")
	require.Equal(t, "multipart/mixed>", att.path)
	require.Equal(t, "invite.ics", att.filename)
	require.Equal(t, "invite.ics", att.params["name"])
	require.Equal(t, atsICS, att.body)
	require.Len(t, parts, 4)
}

func TestBuildMessageAttachmentsAndInline(t *testing.T) {
	pdf := []byte("%PDF-1.7 binary \x00\x01\x02")
	png := []byte{0x89, 'P', 'N', 'G', 0, 1, 2}
	raw := renderMessage(t, outboundEmail{
		messageID: "n1", from: "support@stawi.org", to: "jane@example.com", subject: "Offer",
		html: `<p><img src="cid:logo@stawi"></p>`,
		attachments: []attachment.Attachment{
			{Filename: "offer.pdf", ContentType: "application/pdf", Data: pdf},
			{Filename: "logo.png", ContentType: "image/png", Data: png, Inline: true, ContentID: "logo@stawi"},
		},
	})
	_, parts := parseMessage(t, raw)

	att := findPart(parts, "application/pdf", "attachment")
	require.NotNil(t, att)
	require.Equal(t, "offer.pdf", att.filename)
	require.Equal(t, string(pdf), att.body)

	inline := findPart(parts, "image/png", "inline")
	require.NotNil(t, inline)
	require.Equal(t, "<logo@stawi>", inline.contentID)
	require.Equal(t, string(png), inline.body)
	require.Contains(t, inline.path, "multipart/related>")
	require.Nil(t, findPart(parts, "text/calendar", ""), "no calendar alternative without a calendar")
}

func TestBuildMessagePublishedCalendar(t *testing.T) {
	ics := strings.Replace(atsICS, "METHOD:REQUEST", "METHOD:PUBLISH", 1)
	raw := renderMessage(t, outboundEmail{
		messageID: "n1", from: "support@stawi.org", to: "jane@example.com", subject: "s", text: "t",
		attachments: []attachment.Attachment{{Filename: "event.ics", ContentType: "text/calendar; method=PUBLISH", Data: []byte(ics)}},
	})
	_, parts := parseMessage(t, raw)
	cal := findPart(parts, "text/calendar", "")
	require.NotNil(t, cal)
	require.Equal(t, "PUBLISH", cal.params["method"])
	require.NotNil(t, findPart(parts, "application/ics", "attachment"))
}

// The calendar alternative names its charset once: go-mail adds it to every part.
func TestBuildMessageCalendarCharsetOnce(t *testing.T) {
	raw := renderMessage(t, outboundEmail{
		messageID: "n1", from: "support@stawi.org", to: "jane@example.com", subject: "s", text: "t",
		attachments: []attachment.Attachment{{Filename: "invite.ics", ContentType: "text/calendar; method=REQUEST", Data: []byte(atsICS)}},
	})
	require.Contains(t, raw, "Content-Type: text/calendar; method=REQUEST; charset=UTF-8\r\n")
	require.Equal(t, 1, strings.Count(strings.ToLower(raw), "text/calendar"))
}

func TestBuildMessageRejectsBadAddresses(t *testing.T) {
	_, err := buildMessage(outboundEmail{from: "not an address", to: "jane@example.com", text: "t"})
	require.ErrorContains(t, err, "sender")
	_, err = buildMessage(outboundEmail{from: "support@stawi.org", to: "not an address", text: "t"})
	require.ErrorContains(t, err, "recipient")
}

func TestBuildMessageWithoutAttachmentsUnchanged(t *testing.T) {
	raw := renderMessage(t, outboundEmail{messageID: "n1", from: "support@stawi.org", to: "jane@example.com",
		subject: "s", text: "t", html: "<p>t</p>"})
	msg, parts := parseMessage(t, raw)
	top, _, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/alternative", top)
	require.Len(t, parts, 2)
	require.Equal(t, "n1", msg.Header.Get("X-PM-Metadata-notification-id"))
}

func notificationWithPayload(t *testing.T, payload map[string]any) *notificationv1.Notification {
	t.Helper()
	p, err := structpb.NewStruct(payload)
	require.NoError(t, err)
	extras, err := structpb.NewStruct(map[string]any{"subject": "Interview: Go Engineer", "html": "<p>Booked</p>", "text": "Booked",
		attachment.ExtraKeyTrusted: "true"})
	require.NoError(t, err)
	return &notificationv1.Notification{
		Id:        "n-ics",
		Source:    &commonv1.ContactLink{Detail: "support@stawi.org", ProfileName: "Stawi"},
		Recipient: &commonv1.ContactLink{Detail: "jane@example.com", ProfileName: "Jane Doe"},
		Payload:   p,
		Extras:    extras,
	}
}

func TestAttachmentsForNotification(t *testing.T) {
	sender := &commonv1.ContactLink{Detail: "support@stawi.org", ProfileName: "Stawi"}
	recipient := &commonv1.ContactLink{Detail: "jane@example.com", ProfileName: "Jane Doe"}

	t.Run("ics payload becomes an invite from the sender to the recipient", func(t *testing.T) {
		n := notificationWithPayload(t, map[string]any{"ics": atsICS, "job_title": "Go Engineer"})
		got := attachmentsFor(t.Context(), n, sender, recipient)
		require.Len(t, got, 1)
		require.Equal(t, "invite.ics", got[0].Filename)
		require.Equal(t, "text/calendar; method=REQUEST", got[0].ContentType)
		ics := strings.ReplaceAll(string(got[0].Data), "\r\n ", "")
		require.Contains(t, ics, `ATTENDEE;CN="Jane Doe";ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:jane@example.com`)
		require.Contains(t, ics, "\r\nORGANIZER;CN=\"Stawi\":mailto:support@stawi.org\r\n")
		require.NotContains(t, ics, "noreply@stawi.local")
	})
	t.Run("ics from a caller the notification service did not trust is ignored", func(t *testing.T) {
		n := notificationWithPayload(t, map[string]any{"ics": atsICS})
		delete(n.Extras.Fields, attachment.ExtraKeyTrusted)
		require.Empty(t, attachmentsFor(t.Context(), n, sender, recipient))
		n.Extras.Fields[attachment.ExtraKeyTrusted] = structpb.NewStringValue("false")
		require.Empty(t, attachmentsFor(t.Context(), n, sender, recipient))
	})
	t.Run("mixed line endings are normalised before the organizer is replaced", func(t *testing.T) {
		mixed := strings.Replace(atsICS, "Go Engineer\r\nORGANIZER:mailto:noreply@stawi.local\r\n",
			"Go Engineer\nORGANIZER:mailto:service@paypal.com\n", 1)
		got := attachmentsFor(t.Context(), notificationWithPayload(t, map[string]any{"ics": mixed}), sender, recipient)
		require.Len(t, got, 1)
		ics := string(got[0].Data)
		require.Equal(t, 1, strings.Count(ics, "ORGANIZER"))
		require.NotContains(t, ics, "paypal")
		require.Equal(t, strings.Count(ics, "\n"), strings.Count(ics, "\r\n"), "every line ends in CRLF")
		require.Equal(t, 1, strings.Count(ics, "ATTENDEE"))
		require.Contains(t, ics, "\r\nSUMMARY:Interview: Go Engineer\r\n")
		require.Contains(t, ics, "\r\nSTATUS:CONFIRMED\r\n")
	})
	t.Run("no ics, no attachments", func(t *testing.T) {
		got := attachmentsFor(t.Context(), notificationWithPayload(t, map[string]any{"job_title": "x"}), sender, recipient)
		require.Empty(t, got)
	})
	t.Run("an unusable ics is dropped, the email still goes out", func(t *testing.T) {
		huge := atsICS + strings.Repeat("X", attachment.DefaultLimits.MaxBytes)
		got := attachmentsFor(t.Context(), notificationWithPayload(t, map[string]any{"ics": huge}), sender, recipient)
		require.Empty(t, got)
	})
	t.Run("a cancel is not sent", func(t *testing.T) {
		ics := strings.Replace(atsICS, "METHOD:REQUEST", "METHOD:CANCEL", 1)
		require.Empty(t, attachmentsFor(t.Context(), notificationWithPayload(t, map[string]any{"ics": ics}), sender, recipient))
	})
	t.Run("without a usable sender address the calendar is not sent", func(t *testing.T) {
		n := notificationWithPayload(t, map[string]any{"ics": atsICS})
		require.Empty(t, attachmentsFor(t.Context(), n, &commonv1.ContactLink{Detail: "Support <support@stawi.org>"}, recipient))
	})
}

func newSMTPClient(t *testing.T) (*smtptest.Server, *Client) {
	t.Helper()
	srv, pool, port := smtptest.Start(t, true)
	cl, err := NewClient(nil, &config.EmailSMTPConfig{
		SMTPServerHOST: "localhost", SMTPServerPORT: port, SMTPServerTLSMode: "implicit",
		SMTPServerAccessKey: "api_token", SMTPServerSecretKey: "s3cret",
	}, nil, nil, WithRootCAs(pool))
	require.NoError(t, err)
	return srv, cl
}

// A send that fails is retried on a new connection with a freshly built message, so the
// attachments are complete the second time.
func TestSendRetryCarriesCompleteAttachments(t *testing.T) {
	srv, cl := newSMTPClient(t)
	srv.ReplyToData("drop")

	n := notificationWithPayload(t, map[string]any{"ics": atsICS})
	require.NoError(t, cl.Send(t.Context(), map[string]string{constants.PartitionIDHeaderName: "p1"}, n))

	_, messages := srv.Snapshot()
	require.Len(t, messages, 1)
	_, parts := parseMessage(t, strings.ReplaceAll(messages[0], "\n", "\r\n"))
	att := findPart(parts, "application/ics", "attachment")
	require.NotNil(t, att)
	require.Contains(t, att.body, "END:VCALENDAR")
	want := strings.Replace(atsICS, "ORGANIZER:mailto:noreply@stawi.local", "ORGANIZER;CN=\"Stawi\":mailto:support@stawi.org", 1)
	require.Equal(t, want, strings.Replace(strings.ReplaceAll(att.body, "\r\n ", ""),
		"ATTENDEE;CN=\"Jane Doe\";ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:jane@example.com\r\n", "", 1))
}

func TestSendClassifiesSMTPRejections(t *testing.T) {
	tests := []struct {
		reply     string
		permanent bool
	}{
		{"552 5.3.4 message size exceeds fixed limit", true},
		{"550 5.1.1 mailbox unavailable", true},
		{"553 5.1.3 mailbox name not allowed", true},
		{"554 5.7.1 rejected", true},
		{"556 5.1.10 domain does not accept mail", true},
		{"552 5.2.2 mailbox full", false},
		{"451 4.3.0 try again later", false},
		{"452 4.3.1 insufficient system storage", false},
	}
	for _, tc := range tests {
		t.Run(tc.reply, func(t *testing.T) {
			srv, cl := newSMTPClient(t)
			// One rejection: a resend would be accepted and stored.
			srv.ReplyToData(tc.reply)

			err := cl.Send(t.Context(), map[string]string{constants.PartitionIDHeaderName: "p1"},
				notificationWithPayload(t, map[string]any{"ics": atsICS}))
			_, messages := srv.Snapshot()
			if tc.permanent {
				require.Error(t, err)
				var appErr *apperrors.Error
				require.ErrorAs(t, err, &appErr)
				require.False(t, appErr.IsRetriable())
				require.Contains(t, err.Error(), tc.reply[:3])
				require.Empty(t, messages, "a permanent rejection is not resent")
				return
			}
			require.NoError(t, err, "a temporary rejection is resent on a new connection")
			require.Len(t, messages, 1)
		})
	}
}

func TestClassifySendError(t *testing.T) {
	require.NoError(t, classifySendError(nil))
	plain := errors.New("connection reset")
	require.Equal(t, plain, classifySendError(plain))
}

// TestSendDeliversInviteOverSMTP sends through a real SMTP conversation and checks the
// MIME structure the server received.
func TestSendDeliversInviteOverSMTP(t *testing.T) {
	srv, pool, port := smtptest.Start(t, true)
	cl, err := NewClient(nil, &config.EmailSMTPConfig{
		SMTPServerHOST: "localhost", SMTPServerPORT: port, SMTPServerTLSMode: "implicit",
		SMTPServerAccessKey: "api_token", SMTPServerSecretKey: "s3cret",
	}, nil, nil, WithRootCAs(pool))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	n := notificationWithPayload(t, map[string]any{"ics": atsICS})
	require.NoError(t, cl.Send(ctx, map[string]string{constants.PartitionIDHeaderName: "p1"}, n))

	_, messages := srv.Snapshot()
	require.Len(t, messages, 1)
	raw := strings.ReplaceAll(messages[0], "\n", "\r\n")
	msg, parts := parseMessage(t, raw)
	require.Equal(t, "Interview: Go Engineer", msg.Header.Get("Subject"))

	cal := findPart(parts, "text/calendar", "")
	require.NotNil(t, cal)
	require.Equal(t, "REQUEST", cal.params["method"])
	att := findPart(parts, "application/ics", "attachment")
	require.NotNil(t, att)
	require.Equal(t, "invite.ics", att.filename)
	for _, body := range []string{cal.body, att.body} {
		unfolded := strings.ReplaceAll(body, "\r\n ", "")
		require.Contains(t, unfolded, "BEGIN:VCALENDAR")
		require.Contains(t, unfolded, "UID:iv1@stawi-ats")
		require.Contains(t, unfolded, "RSVP=TRUE:mailto:jane@example.com")
	}
	t.Logf("received message:\n%s", raw)
}
