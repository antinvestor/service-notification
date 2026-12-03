package utility

import (
	"context"
	"errors"
	"fmt"
	"io"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
)

// ForwardInbound hands one inbound message to the notification service and waits for
// its acknowledgement. Errors are returned as they come, so IsTransient applies.
func ForwardInbound(ctx context.Context, cli notificationv1connect.NotificationServiceClient, n *notificationv1.Notification) error {
	stream, err := cli.Receive(ctx, &notificationv1.ReceiveRequest{Data: []*notificationv1.Notification{n}})
	if err != nil {
		return fmt.Errorf("forward inbound message: %w", err)
	}
	defer func() { _ = stream.Close() }()
	for {
		if _, err = stream.Receive(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("forward inbound message: %w", err)
		}
	}
}
