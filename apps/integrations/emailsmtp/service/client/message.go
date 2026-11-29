package client

import (
	"bytes"
	"context"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/pkg/attachment"
	"github.com/pitabwire/util"
	"github.com/wneessen/go-mail"
)

// calendarAttachmentType is the content type of an invite's downloadable copy. The
// text/calendar alternative carries the iTIP method; the attachment is offered as a
// plain .ics file, as calendar servers send it.
const calendarAttachmentType mail.ContentType = "application/ics"

// outboundEmail is everything one email is built from.
type outboundEmail struct {
	messageID   string
	from        string
	to          string
	subject     string
	text        string
	html        string
	attachments []attachment.Attachment
}

// attachmentsFor returns the attachments a notification carries. Clients without
// attachment support pass a calendar as the "ics" template variable; it is sent as
// invite.ics on a best-effort basis: a calendar that cannot be attached is dropped and
// the email still goes out, as it did before attachments were supported. A calendar
// invite without attendees gets the recipient as attendee.
func attachmentsFor(ctx context.Context, n *notificationv1.Notification, recipient *commonv1.ContactLink) []attachment.Attachment {
	prepared, err := attachment.Prepare(attachment.FromPayload(n.GetPayload().AsMap()), attachment.DefaultLimits)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("notification_id", n.GetId()).
			Warn("ics template variable cannot be attached, sending without it")
		return nil
	}
	return withAttendees(prepared, recipient)
}

// withAttendees adds the recipient to calendar invites that name no attendee, unless
// that would take an attachment over the limits.
func withAttendees(prepared []attachment.Attachment, recipient *commonv1.ContactLink) []attachment.Attachment {
	out := make([]attachment.Attachment, len(prepared))
	copy(out, prepared)
	for i, a := range out {
		if a.CalendarMethod() != "REQUEST" {
			continue
		}
		data, added := attachment.WithAttendee(a.Data, recipient.GetDetail(), recipient.GetProfileName())
		if !added {
			continue
		}
		out[i].Data = data
		if _, err := attachment.Prepare(out, attachment.DefaultLimits); err != nil {
			out[i].Data = a.Data
		}
	}
	return out
}

// buildMessage composes the MIME message:
//
//	multipart/mixed
//	├── multipart/related                 (only with inline attachments)
//	│   ├── multipart/alternative
//	│   │   ├── text/plain
//	│   │   ├── text/html
//	│   │   └── text/calendar; method=…   (the first calendar with an iTIP method)
//	│   └── inline attachments
//	└── attachments                       (calendars as application/ics)
func buildMessage(email outboundEmail) (*mail.Msg, error) {
	msg := mail.NewMsg()

	if email.from != "" {
		if err := msg.From(email.from); err != nil {
			return nil, err
		}
	}
	if err := msg.To(email.to); err != nil {
		return nil, err
	}

	msg.SetGenHeader("X-PM-Metadata-notification-id", email.messageID)
	msg.Subject(email.subject)

	if email.text != "" {
		msg.SetBodyString(mail.TypeTextPlain, email.text)
	}
	if email.html != "" {
		msg.AddAlternativeString(mail.TypeTextHTML, email.html)
	}

	invite := false
	for _, a := range email.attachments {
		contentType := mail.ContentType(a.ContentType)
		if a.IsCalendar() && a.CalendarMethod() != "" {
			if !invite {
				msg.AddAlternativeString(contentType, string(a.Data))
				invite = true
			}
			contentType = calendarAttachmentType
		}

		opts := []mail.FileOption{mail.WithFileContentType(contentType)}
		if a.Inline {
			msg.EmbedReadSeeker(a.Filename, bytes.NewReader(a.Data), append(opts, mail.WithFileContentID("<"+a.ContentID+">"))...)
			continue
		}
		msg.AttachReadSeeker(a.Filename, bytes.NewReader(a.Data), opts...)
	}

	return msg, nil
}
