package service

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"

	"github.com/rs/xid"
)

// An xid is 12 bytes: 4 of big-endian unix seconds, then machine, process and counter.
// Two things read the time back out of an id, so neither id this service derives may
// carry a made-up one:
//   - Frame sets a row's created_at from the id it is created with, and retention
//     deletes by created_at;
//   - chat orders and pages a room's history by event id.
const (
	xidTimeBytes = 4
	xidRawBytes  = 12
)

// inboundNotificationID derives the notification id of a message a person wrote in chat.
// It keeps the time of chat's own event id (when the person wrote it) and fills the rest
// from a hash of that id, so a redelivery maps to the same notification, which the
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

// eventIDFor derives the chat event id of a reply to the notification. Chat sorts a room
// by id, so the id is the notification's own id, which already sorts replies in the order
// they were made (same time, then the minting machine's counter), with one lift: a reply
// never carries a time before the person's message it answers. The answered message is
// the notification's parent, an inbound notification whose id carries the message's time
// (inboundNotificationID); the reply is placed one second after it, because an id's time
// has one-second resolution and, within the same second, the order of ids minted by
// different machines is arbitrary. Without a parent the notification's own time is used.
// The id is a pure function of the two ids, so a redelivery sends the same event, which
// chat treats as already sent.
func eventIDFor(notificationID, parentID string) (string, error) {
	source, err := xid.FromString(notificationID)
	if err != nil {
		return "", fmt.Errorf("notification id %q is not an xid: %w", notificationID, err)
	}

	id := source
	if parent, parentErr := xid.FromString(parentID); parentErr == nil {
		floor := binary.BigEndian.Uint32(parent[:xidTimeBytes]) + 1
		if binary.BigEndian.Uint32(id[:xidTimeBytes]) < floor {
			binary.BigEndian.PutUint32(id[:xidTimeBytes], floor)
		}
	}
	return id.String(), nil
}
