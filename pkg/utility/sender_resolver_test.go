package utility

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
)

type fakeContacts struct {
	mu          sync.Mutex
	linked      map[string]string // contact id -> profile id
	createErr   error
	lookupErr   error
	createCalls int
	lookupCalls int
}

func contactIDFor(number string) string { return "c" + number[1:] }

func (f *fakeContacts) CreateContact(_ context.Context, req *profilev1.CreateContactRequest) (*profilev1.CreateContactResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.createErr != nil {
		return nil, f.createErr
	}
	return &profilev1.CreateContactResponse{Data: &profilev1.ContactObject{
		Id: contactIDFor(req.GetContact()), Type: profilev1.ContactType_MSISDN, Detail: req.GetContact(),
	}}, nil
}

func (f *fakeContacts) GetByContact(_ context.Context, req *profilev1.GetByContactRequest) (*profilev1.GetByContactResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookupCalls++
	if f.lookupErr != nil {
		return nil, f.lookupErr
	}
	contact := &profilev1.ContactObject{Id: req.GetContact(), Type: profilev1.ContactType_MSISDN}
	profile := &profilev1.ProfileObject{Type: profilev1.ProfileType_PERSON, Contacts: []*profilev1.ContactObject{contact}}
	profile.Id = f.linked[req.GetContact()]
	return &profilev1.GetByContactResponse{Data: profile}, nil
}

func (f *fakeContacts) calls() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.createCalls, f.lookupCalls
}

func TestSenderResolverResolve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		number        string
		linked        map[string]string
		createErr     error
		lookupErr     error
		want          SenderContact
		wantErr       bool
		wantTransient bool
		wantInvalid   bool
	}{
		{name: "unlinked contact has no profile", number: "+254712345678",
			want: SenderContact{ContactID: "c254712345678"}},
		{name: "number without plus is normalised", number: "254712345678",
			want: SenderContact{ContactID: "c254712345678"}},
		{name: "linked contact carries profile", number: "+254700000001", linked: map[string]string{"c254700000001": "prof-1"},
			want: SenderContact{ContactID: "c254700000001", ProfileID: "prof-1", ProfileType: "PERSON"}},
		{name: "lookup not found means unlinked", number: "+254700000002", lookupErr: connect.NewError(connect.CodeNotFound, "x"),
			want: SenderContact{ContactID: "c254700000002"}},
		{name: "profile unavailable is transient", number: "+254700000003", createErr: connect.NewError(connect.CodeUnavailable, "down"),
			wantErr: true, wantTransient: true},
		{name: "lookup timeout is transient", number: "+254700000004", lookupErr: connect.NewError(connect.CodeDeadlineExceeded, "slow"),
			wantErr: true, wantTransient: true},
		{name: "invalid number is permanent", number: "+12", createErr: connect.NewError(connect.CodeInvalidArgument, "bad"),
			wantErr: true, wantInvalid: true},
		{name: "empty number is permanent", number: "  ", wantErr: true, wantInvalid: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeContacts{linked: tt.linked, createErr: tt.createErr, lookupErr: tt.lookupErr}
			got, err := NewSenderResolver(fake, time.Minute).Resolve(context.Background(), tt.number)
			if tt.wantErr {
				require.Error(t, err)
				require.Equal(t, tt.wantTransient, IsTransient(err), "transient")
				require.Equal(t, tt.wantInvalid, errors.Is(err, ErrInvalidSender), "invalid sender")
				if len(tt.number) > 4 {
					require.NotContains(t, err.Error(), tt.number[1:], "errors must not carry the number")
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
			link := got.ContactLink()
			require.Empty(t, link.GetDetail())
			require.Equal(t, tt.want.ContactID, link.GetContactId())
		})
	}
}

func TestSenderResolverCaches(t *testing.T) {
	t.Parallel()
	fake := &fakeContacts{}
	resolver := NewSenderResolver(fake, 150*time.Millisecond)
	ctx := context.Background()

	for range 3 {
		got, err := resolver.Resolve(ctx, "+254712345678")
		require.NoError(t, err)
		require.Equal(t, "c254712345678", got.ContactID)
	}
	creates, lookups := fake.calls()
	require.Equal(t, 1, creates, "repeat senders are served from the cache")
	require.Equal(t, 1, lookups)

	// A failed resolution is not cached.
	fake.mu.Lock()
	fake.createErr = connect.NewError(connect.CodeUnavailable, "down")
	fake.mu.Unlock()
	_, err := resolver.Resolve(ctx, "+254799999999")
	require.Error(t, err)
	fake.mu.Lock()
	fake.createErr = nil
	fake.linked = map[string]string{"c254712345678": "prof-late"}
	fake.mu.Unlock()
	_, err = resolver.Resolve(ctx, "+254799999999")
	require.NoError(t, err)

	// After the TTL the profile is asked again and a newly linked profile shows up.
	require.Eventually(t, func() bool {
		got, resolveErr := resolver.Resolve(ctx, "+254712345678")
		return resolveErr == nil && got.ProfileID == "prof-late"
	}, 3*time.Second, 50*time.Millisecond)
}

func TestIsTransient(t *testing.T) {
	t.Parallel()
	require.False(t, IsTransient(nil))
	require.True(t, IsTransient(errors.New("dial tcp: connection refused")))
	require.True(t, IsTransient(connect.NewError(connect.CodeUnauthenticated, "expired")))
	require.False(t, IsTransient(connect.NewError(connect.CodeFailedPrecondition, "x")))
	require.False(t, IsTransient(ErrInvalidSender))
}

// New senders are bounded per route per minute; cached senders and other routes are
// not affected, and the limit is transient (the provider redelivers).
func TestSenderResolverCreateLimitPerRoute(t *testing.T) {
	t.Parallel()
	resolver := NewSenderResolver(&fakeContacts{}, time.Minute).WithCreateLimit(2)
	ctx := context.Background()

	_, err := resolver.ResolveForRoute(ctx, "route-a", "+254700000001")
	require.NoError(t, err)
	_, err = resolver.ResolveForRoute(ctx, "route-a", "+254700000002")
	require.NoError(t, err)
	_, err = resolver.ResolveForRoute(ctx, "route-a", "+254700000003")
	require.ErrorIs(t, err, ErrSenderRateLimited)
	require.True(t, IsTransient(err), "the provider redelivers later")

	_, err = resolver.ResolveForRoute(ctx, "route-a", "+254700000001")
	require.NoError(t, err, "a cached sender does not count")
	_, err = resolver.ResolveForRoute(ctx, "route-b", "+254700000003")
	require.NoError(t, err, "another route has its own budget")
}
