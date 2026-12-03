package utility

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/cache"
	"github.com/pitabwire/util"
)

// DefaultSenderCacheTTL is how long a resolved sender is reused before profile is asked
// again. A contact linked to a profile meanwhile shows its profile id after at most this.
const DefaultSenderCacheTTL = 2 * time.Minute

// SenderContactClient is the part of the profile service the sender resolver uses.
type SenderContactClient interface {
	CreateContact(context.Context, *profilev1.CreateContactRequest) (*profilev1.CreateContactResponse, error)
	GetByContact(context.Context, *profilev1.GetByContactRequest) (*profilev1.GetByContactResponse, error)
}

// SenderContact is a message sender as profile-service references. ProfileID (and
// ProfileType) are set only when the contact is already linked to a profile.
type SenderContact struct {
	ContactID   string `json:"contact_id"`
	ProfileID   string `json:"profile_id,omitempty"`
	ProfileType string `json:"profile_type,omitempty"`
}

// ContactLink is the notification source for the sender; it never carries the number.
func (s SenderContact) ContactLink() *commonv1.ContactLink {
	return &commonv1.ContactLink{ContactId: s.ContactID, ProfileId: s.ProfileID, ProfileType: s.ProfileType}
}

// SenderResolver turns an inbound sender's phone number into a profile contact. The
// contact is created when missing (CreateContact is get-or-create of a standalone
// contact); profiles are never created. Results are cached in memory for a short TTL,
// keyed by a hash of the number. Numbers are never logged.
type SenderResolver struct {
	profileCli SenderContactClient
	cache      cache.Cache[string, SenderContact]
	ttl        time.Duration
}

// NewSenderResolver builds a resolver whose cache keeps entries for ttl
// (DefaultSenderCacheTTL when ttl <= 0). The in-memory cache is bounded by frame's
// entry limit and evicts expired entries in the background.
func NewSenderResolver(profileCli SenderContactClient, ttl time.Duration) *SenderResolver {
	if ttl <= 0 {
		ttl = DefaultSenderCacheTTL
	}
	return &SenderResolver{
		profileCli: profileCli,
		cache:      cache.NewGenericCache[string, SenderContact](cache.NewInMemoryCache(), nil),
		ttl:        ttl,
	}
}

// ErrInvalidSender is returned for a sender number profile cannot hold as a contact.
var ErrInvalidSender = errors.New("sender is not a valid contact")

// Resolve returns the sender's contact (and profile, when linked). number is an
// E.164 phone number; a leading '+' is added when missing. Errors from the profile
// service are returned wrapped; IsTransient tells whether a retry may succeed.
func (r *SenderResolver) Resolve(ctx context.Context, number string) (SenderContact, error) {
	number = strings.TrimSpace(number)
	if number == "" {
		return SenderContact{}, ErrInvalidSender
	}
	if !strings.HasPrefix(number, "+") {
		number = "+" + number
	}
	key := senderCacheKey(number)

	if cached, found, err := r.cache.Get(ctx, key); err == nil && found && cached.ContactID != "" {
		return cached, nil
	}

	created, err := r.profileCli.CreateContact(ctx, &profilev1.CreateContactRequest{Contact: number})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeInvalidArgument {
			return SenderContact{}, fmt.Errorf("%w: profile rejected it", ErrInvalidSender)
		}
		return SenderContact{}, sanitised("create sender contact", err)
	}
	sender := SenderContact{ContactID: created.GetData().GetId()}
	if sender.ContactID == "" {
		return SenderContact{}, fmt.Errorf("%w: profile returned no contact id", ErrInvalidSender)
	}

	linked, err := r.profileCli.GetByContact(ctx, &profilev1.GetByContactRequest{Contact: sender.ContactID})
	switch {
	case err == nil:
		// An unlinked contact comes back as a synthetic profile without an id.
		if profile := linked.GetData(); profile.GetId() != "" {
			sender.ProfileID = profile.GetId()
			sender.ProfileType = profile.GetType().String()
		}
	case connect.CodeOf(err) == connect.CodeNotFound:
		// Just created: treat as not linked.
	default:
		return SenderContact{}, sanitised("look up sender profile", err)
	}

	if setErr := r.cache.Set(ctx, key, sender, r.ttl); setErr != nil {
		util.Log(ctx).WithError(setErr).Debug("could not cache resolved sender")
	}
	return sender, nil
}

// sanitised keeps only the code of a profile error: its message may echo the number.
func sanitised(op string, err error) error {
	code := connect.CodeOf(err)
	return connect.NewError(code, fmt.Sprintf("%s failed (%s)", op, code))
}

func senderCacheKey(number string) string {
	sum := sha256.Sum256([]byte("sender:" + number))
	return hex.EncodeToString(sum[:])
}

// IsTransient reports whether an error from a peer call may succeed when retried, so a
// webhook should answer non-2xx and let the provider redeliver.
func IsTransient(err error) bool {
	if err == nil || errors.Is(err, ErrInvalidSender) {
		return false
	}
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeAlreadyExists,
		connect.CodeFailedPrecondition, connect.CodeOutOfRange, connect.CodeUnimplemented:
		return false
	default:
		// Unavailable, DeadlineExceeded, Internal, Unknown (includes transport errors),
		// ResourceExhausted, Aborted, Canceled, and auth failures (an expired token or a
		// missing grant is fixed by an operator; the provider keeps redelivering meanwhile).
		return true
	}
}
