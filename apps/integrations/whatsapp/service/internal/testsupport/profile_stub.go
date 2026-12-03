package testsupport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// ProfileStub mimics profile's contact semantics: CreateContact is get-or-create of a
// standalone contact keyed by number; GetByContact returns the linked profile, or a
// synthetic profile without an id holding just the contact when it is not linked.
type ProfileStub struct {
	profilev1connect.UnimplementedProfileServiceHandler

	mu sync.Mutex
	// Linked maps a contact id to the profile it belongs to.
	Linked map[string]string
	// CreateErr, when set, fails CreateContact.
	CreateErr error

	numbers     map[string]string // contact id -> number
	CreateCalls int
}

// ContactID is the id the stub gives the contact for number; like profile's ids it
// does not reveal the number.
func ContactID(number string) string {
	sum := sha256.Sum256([]byte(number))
	return "wc" + hex.EncodeToString(sum[:])[:16]
}

// SeedContact registers a contact (as if created earlier) so GetByContact can return it.
func (p *ProfileStub) SeedContact(number string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.numbers == nil {
		p.numbers = map[string]string{}
	}
	id := ContactID(number)
	p.numbers[id] = number
	return id
}

// SetCreateErr changes the CreateContact failure (nil to succeed again).
func (p *ProfileStub) SetCreateErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.CreateErr = err
}

// Calls returns how often CreateContact ran.
func (p *ProfileStub) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.CreateCalls
}

func (p *ProfileStub) CreateContact(_ context.Context, req *profilev1.CreateContactRequest) (*profilev1.CreateContactResponse, error) {
	p.mu.Lock()
	p.CreateCalls++
	err := p.CreateErr
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	number := req.GetContact()
	if !strings.HasPrefix(number, "+") || len(number) < 8 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "not a contact")
	}
	id := p.SeedContact(number)
	return &profilev1.CreateContactResponse{Data: &profilev1.ContactObject{Id: id, Type: profilev1.ContactType_MSISDN, Detail: number}}, nil
}

func (p *ProfileStub) GetByContact(_ context.Context, req *profilev1.GetByContactRequest) (*profilev1.GetByContactResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	number, ok := p.numbers[req.GetContact()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "contact not found")
	}
	contact := &profilev1.ContactObject{Id: req.GetContact(), Type: profilev1.ContactType_MSISDN, Detail: number}
	return &profilev1.GetByContactResponse{Data: &profilev1.ProfileObject{
		Id: p.Linked[req.GetContact()], Type: profilev1.ProfileType_PERSON, Contacts: []*profilev1.ContactObject{contact},
	}}, nil
}

// NewProfileClient serves the stub over HTTP and returns a Connect client for it.
func NewProfileClient(t *testing.T, stub *ProfileStub) profilev1connect.ProfileServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, stub)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return profilev1connect.NewProfileServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
}
