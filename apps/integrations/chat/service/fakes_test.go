package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"buf.build/gen/go/stawi/chat/connectrpc/go/v2/chat/v1/chatv1connect"
	chatv1 "buf.build/gen/go/stawi/chat/protocolbuffers/go/chat/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// fakeChat is an in-process chat service.
type fakeChat struct {
	chatv1connect.UnimplementedChatServiceHandler

	mu          sync.Mutex
	rooms       []*chatv1.CreateRoomRequest
	events      []*chatv1.RoomEvent
	roomFor     func(profileID string, call int) (string, error)
	sendErrs    []error // RPC errors, consumed one per SendEvent call
	ackErrs     []error // per-event ack errors, consumed one per SendEvent call
	noAck       bool
	createCalls map[string]int
}

func newFakeChat() *fakeChat {
	return &fakeChat{
		createCalls: map[string]int{},
		roomFor: func(profileID string, _ int) (string, error) {
			return "room-" + profileID, nil
		},
	}
}

func (f *fakeChat) CreateRoom(_ context.Context, req *chatv1.CreateRoomRequest) (*chatv1.CreateRoomResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rooms = append(f.rooms, req)
	profileID := req.GetMembers()[0].GetProfileId()
	f.createCalls[profileID]++
	id, err := f.roomFor(profileID, f.createCalls[profileID])
	if err != nil {
		return nil, err
	}
	return &chatv1.CreateRoomResponse{Room: &chatv1.Room{Id: id}}, nil
}

func (f *fakeChat) SendEvent(_ context.Context, req *chatv1.SendEventRequest) (*chatv1.SendEventResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sendErrs) > 0 {
		err := f.sendErrs[0]
		f.sendErrs = f.sendErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	var ackErr error
	if len(f.ackErrs) > 0 {
		ackErr = f.ackErrs[0]
		f.ackErrs = f.ackErrs[1:]
	}
	resp := &chatv1.SendEventResponse{}
	for _, ev := range req.GetEvent() {
		if f.noAck {
			continue
		}
		ack := &chatv1.AckEvent{RoomId: ev.GetRoomId(), EventId: []string{ev.GetId()}}
		if ackErr != nil {
			ack.Error = &commonv1.ErrorDetail{Code: int32(connect.CodeOf(ackErr)), Message: ackErr.Error()}
		} else {
			f.events = append(f.events, ev)
		}
		resp.Ack = append(resp.Ack, ack)
	}
	return resp, nil
}

func (f *fakeChat) snapshot() ([]*chatv1.CreateRoomRequest, []*chatv1.RoomEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*chatv1.CreateRoomRequest(nil), f.rooms...), append([]*chatv1.RoomEvent(nil), f.events...)
}

func (f *fakeChat) client(t *testing.T) chatv1connect.ChatServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	chatv1connect.RegisterChatServiceHandler(server, f)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return chatv1connect.NewChatServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
}

// fakeNotification records status updates and received inbound messages.
type fakeNotification struct {
	notificationv1connect.UnimplementedNotificationServiceHandler

	mu         sync.Mutex
	statuses   []*commonv1.StatusUpdateRequest
	received   []*notificationv1.Notification
	receiveErr error
}

func (f *fakeNotification) StatusUpdate(_ context.Context, req *commonv1.StatusUpdateRequest) (*commonv1.StatusUpdateResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, req)
	return &commonv1.StatusUpdateResponse{Data: &commonv1.StatusResponse{Id: req.GetId()}}, nil
}

func (f *fakeNotification) Receive(_ context.Context, req *notificationv1.ReceiveRequest, stream notificationv1connect.NotificationServiceReceiveServerStream) error {
	f.mu.Lock()
	if f.receiveErr != nil {
		err := f.receiveErr
		f.mu.Unlock()
		return err
	}
	f.received = append(f.received, req.GetData()...)
	f.mu.Unlock()
	return stream.Send(&notificationv1.ReceiveResponse{})
}

func (f *fakeNotification) snapshot() ([]*commonv1.StatusUpdateRequest, []*notificationv1.Notification) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*commonv1.StatusUpdateRequest(nil), f.statuses...), append([]*notificationv1.Notification(nil), f.received...)
}

func (f *fakeNotification) client(t *testing.T) notificationv1connect.NotificationServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, f)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
}
