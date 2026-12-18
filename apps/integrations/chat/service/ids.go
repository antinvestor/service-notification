package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/rs/xid"
)

// An xid is 12 bytes: 4 of big-endian unix seconds, then machine, process and counter.
// Chat orders and pages a room's history by event id, so the ids this service derives
// carry a real time. That time is only as good as its source: chat accepts event ids
// chosen by the client, so an inbound id (and the created_at Frame derives from it) may
// be dated anywhere. Nothing that must be trustworthy reads it: retention goes by
// received_at, which the database writes. The dated id serves ordering and
// deduplication only.
const (
	xidTimeBytes = 4
	xidRawBytes  = 12
)

// inboundNotificationID derives the notification id of a message a person wrote in chat.
// It keeps the time of chat's own event id (when the person wrote it) and fills the rest
// from a hash of that id (unkeyed on purpose: the sender already knows its input, and
// only services can create notifications), so a redelivery maps to the same notification, which the
// notification service deduplicates only when the id is a valid xid.
func inboundNotificationID(chatEventID string) (string, error) {
	source, err := xid.FromString(chatEventID)
	if err != nil {
		return "", fmt.Errorf("chat event id %q is not an xid: %w", chatEventID, err)
	}
	sum := sha256.Sum256([]byte("chat-inbound:" + chatEventID))

	var id xid.ID
	copy(id[:xidTimeBytes], source[:xidTimeBytes])
	copy(id[xidTimeBytes:], sum[:xidRawBytes-xidTimeBytes])
	return id.String(), nil
}

// EventIDFor derives the chat event id of a reply to the notification. Chat sorts a room
// by id, so the id carries the notification's time in its first four bytes, lifted so a
// reply never carries a time before the person's message it answers: the answered message
// is the notification's parent, an inbound notification whose id carries the message's
// time (inboundNotificationID), and the reply is placed one second after it. The other
// eight bytes are an HMAC of the notification id under a secret: the notification id itself
// is visible to people and partly predictable (so is a plain hash of it), and chat's duplicate check is global, so it must
// never appear in chat (a guessed id posted first would swallow the reply). Replies made
// within the same second may therefore sort either way; one message per person is
// answered at a time, so that is accepted. The id is a pure function of the two ids, so a
// redelivery sends the same event, which chat treats as already sent.
func EventIDFor(secret []byte, notificationID, parentID string) (string, error) {
	source, err := xid.FromString(notificationID)
	if err != nil {
		return "", fmt.Errorf("notification id %q is not an xid: %w", notificationID, err)
	}

	var id xid.ID
	copy(id[:xidTimeBytes], source[:xidTimeBytes])
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("chat-reply:" + notificationID))
	copy(id[xidTimeBytes:], mac.Sum(nil)[:xidRawBytes-xidTimeBytes])
	if parent, parentErr := xid.FromString(parentID); parentErr == nil {
		// One second after the message answered. A parent at the largest time (a client may
		// date its message there) has no second after it: the sum would wrap to 1970 and
		// sort the reply first, so the floor stays at the maximum. The reply is then in
		// the parent's second and orders after it only by the id's remaining bytes. It is
		// deliberately not clamped to the server's time: that would sort the reply before
		// a message dated in the future, which is what this lift exists to prevent.
		floor := binary.BigEndian.Uint32(parent[:xidTimeBytes])
		if floor < math.MaxUint32 {
			floor++
		}
		if binary.BigEndian.Uint32(id[:xidTimeBytes]) < floor {
			binary.BigEndian.PutUint32(id[:xidTimeBytes], floor)
		}
	}
	return id.String(), nil
}
