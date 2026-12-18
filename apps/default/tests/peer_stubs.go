package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"buf.build/gen/go/antinvestor/tenancy/connectrpc/go/v2/tenancy/v1/tenancyv1connect"
	tenancyv1 "buf.build/gen/go/antinvestor/tenancy/protocolbuffers/go/tenancy/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// ProfileStub is an in-process profile service: every contact id resolves to a profile
// owning that single contact, typed by its shape (email address or phone number).
// Contact ids containing "missing" are not found, so tests can exercise that path.
type ProfileStub struct {
	profilev1connect.UnimplementedProfileServiceHandler
}

// stubEmails maps a phone contact id to the id of an email contact on the same
// profile; see GiveStubContactEmail.
var stubEmails sync.Map

// GiveStubContactEmail adds an email contact to the profile the stub returns for the
// phone contactID and returns its id. The email contact resolves back to the same
// profile.
func GiveStubContactEmail(t *testing.T, contactID string) string {
	t.Helper()
	emailID := "email-of-" + contactID
	stubEmails.Store(contactID, emailID)
	stubEmails.Store(emailID, contactID)
	t.Cleanup(func() { stubEmails.Delete(contactID); stubEmails.Delete(emailID) })
	return emailID
}

func stubContact(contactID string) *profilev1.ContactObject {
	if strings.Contains(contactID, "@") || strings.Contains(contactID, "email") {
		return &profilev1.ContactObject{Id: contactID, Type: profilev1.ContactType_EMAIL,
			Detail: contactID + "@example.com", Verified: true}
	}
	return &profilev1.ContactObject{Id: contactID, Type: profilev1.ContactType_MSISDN, Detail: "+254700000000", Verified: true}
}

func profileFor(profileID, contactID string) *profilev1.ProfileObject {
	contacts := []*profilev1.ContactObject{stubContact(contactID)}
	if other, ok := stubEmails.Load(contactID); ok {
		contacts = append(contacts, stubContact(other.(string)))
	}
	return &profilev1.ProfileObject{
		Id:       profileID,
		Type:     profilev1.ProfileType_PERSON,
		Contacts: contacts,
	}
}

func (ProfileStub) GetByContact(_ context.Context, req *profilev1.GetByContactRequest) (*profilev1.GetByContactResponse, error) {
	contact := req.GetContact()
	if contact == "" || strings.Contains(contact, "missing") {
		return nil, connect.NewError(connect.CodeNotFound, "profile not found")
	}
	return &profilev1.GetByContactResponse{Data: profileFor("profile-of-"+contact, contact)}, nil
}

func (ProfileStub) GetById(_ context.Context, req *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error) {
	id := req.GetId()
	if id == "" || strings.Contains(id, "missing") {
		return nil, connect.NewError(connect.CodeNotFound, "profile not found")
	}
	if strings.Contains(id, "nocontacts") {
		// A profile with no contacts at all (e.g. a person reached only through chat).
		return &profilev1.GetByIdResponse{Data: &profilev1.ProfileObject{Id: id, Type: profilev1.ProfileType_PERSON}}, nil
	}
	return &profilev1.GetByIdResponse{Data: profileFor(id, "contact-of-"+id)}, nil
}

// TenancyStub answers partition lookups with an empty partition.
type TenancyStub struct {
	tenancyv1connect.UnimplementedTenancyServiceHandler
}

func (TenancyStub) GetPartition(_ context.Context, req *tenancyv1.GetPartitionRequest) (*tenancyv1.GetPartitionResponse, error) {
	return &tenancyv1.GetPartitionResponse{Data: &tenancyv1.PartitionObject{Id: req.GetId(), Name: "test"}}, nil
}

// NewPeerClients serves both stubs over HTTP for the lifetime of the test.
func NewPeerClients(t *testing.T) (profilev1connect.ProfileServiceClient, tenancyv1connect.TenancyServiceClient) {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, ProfileStub{})
	tenancyv1connect.RegisterTenancyServiceHandler(server, TenancyStub{})
	connecthttp.Mount(mux, server)

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return profilev1connect.NewProfileServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL))),
		tenancyv1connect.NewTenancyServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
}
