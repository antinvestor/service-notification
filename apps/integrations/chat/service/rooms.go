// Package service moves notifications between the notification service and Stawi chat.
package service

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/stawi/chat/connectrpc/go/v2/chat/v1/chatv1connect"
	chatv1 "buf.build/gen/go/stawi/chat/protocolbuffers/go/chat/v1"
)

var errNoRoom = errors.New("chat returned no room")

// RoomResolver finds the private bot room between this service and a person. Chat
// resolves or creates the room (CreateRoom with type BOT is idempotent per person), so
// the cache only saves round trips; a wrong entry is repaired by Evict.
type RoomResolver struct {
	chat chatv1connect.ChatServiceClient
	name string

	mu    sync.Mutex
	size  int
	order *list.List // front = most recently used
	items map[string]*list.Element
}

type roomEntry struct{ profileID, roomID string }

// NewRoomResolver caches up to size profile -> room id pairs.
func NewRoomResolver(chat chatv1connect.ChatServiceClient, roomName string, size int) *RoomResolver {
	return &RoomResolver{
		chat:  chat,
		name:  roomName,
		size:  max(size, 1),
		order: list.New(),
		items: map[string]*list.Element{},
	}
}

// Resolve returns the profile's bot room id.
func (r *RoomResolver) Resolve(ctx context.Context, profileID string) (string, error) {
	if roomID, ok := r.cached(profileID); ok {
		return roomID, nil
	}

	resp, err := r.chat.CreateRoom(ctx, &chatv1.CreateRoomRequest{
		Name:      r.name,
		Type:      chatv1.RoomType_ROOM_TYPE_BOT,
		IsPrivate: true,
		Members:   []*commonv1.ContactLink{{ProfileId: profileID}},
	})
	if err != nil {
		return "", fmt.Errorf("resolve bot room: %w", err)
	}
	roomID := resp.GetRoom().GetId()
	if roomID == "" {
		return "", errNoRoom
	}

	r.store(profileID, roomID)
	return roomID, nil
}

// Evict forgets a profile's room so the next Resolve asks chat again.
func (r *RoomResolver) Evict(profileID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if el, ok := r.items[profileID]; ok {
		r.order.Remove(el)
		delete(r.items, profileID)
	}
}

func (r *RoomResolver) cached(profileID string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	el, ok := r.items[profileID]
	if !ok {
		return "", false
	}
	r.order.MoveToFront(el)
	entry, _ := el.Value.(*roomEntry)
	return entry.roomID, true
}

func (r *RoomResolver) store(profileID, roomID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if el, ok := r.items[profileID]; ok {
		entry, _ := el.Value.(*roomEntry)
		entry.roomID = roomID
		r.order.MoveToFront(el)
		return
	}
	r.items[profileID] = r.order.PushFront(&roomEntry{profileID: profileID, roomID: roomID})
	for r.order.Len() > r.size {
		oldest := r.order.Back()
		entry, _ := oldest.Value.(*roomEntry)
		delete(r.items, entry.profileID)
		r.order.Remove(oldest)
	}
}
