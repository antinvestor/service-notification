package client

import (
	"context"
	"testing"
	"time"

	"github.com/antinvestor/service-notification/apps/integrations/emailsmtp/config"
	"github.com/antinvestor/service-notification/apps/integrations/emailsmtp/service/smtptest"
	"github.com/stretchr/testify/require"
)

func TestResolveTLSMode(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		port    int
		want    TLSMode
		wantErr bool
	}{
		{"auto 465 is implicit", "auto", 465, TLSModeImplicit, false},
		{"auto 587 is starttls", "auto", 587, TLSModeSTARTTLS, false},
		{"auto 25 is starttls", "auto", 25, TLSModeSTARTTLS, false},
		{"empty behaves as auto 465", "", 465, TLSModeImplicit, false},
		{"empty behaves as auto 587", "", 587, TLSModeSTARTTLS, false},
		{"explicit implicit on 587", "implicit", 587, TLSModeImplicit, false},
		{"explicit starttls on 465", "starttls", 465, TLSModeSTARTTLS, false},
		{"case and whitespace tolerant", "  Implicit ", 587, TLSModeImplicit, false},
		{"invalid value errors", "ssl", 465, "", true},
		{"invalid value errors on 587", "none", 587, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveTLSMode(tc.mode, tc.port)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestNewClientRejectsInvalidTLSMode(t *testing.T) {
	_, err := NewClient(nil, &config.EmailSMTPConfig{SMTPServerPORT: 465, SMTPServerTLSMode: "bogus"}, nil, nil)
	require.Error(t, err)
}

func TestCreateMailClientAgainstFakeServer(t *testing.T) {
	tests := []struct {
		name       string
		serverTLS  bool // implicit server
		mode       string
		wantConnOK bool
	}{
		{"implicit mode against implicit server", true, "implicit", true},
		{"starttls mode against starttls server", false, "starttls", true},
		{"starttls mode against implicit server fails", true, "starttls", false},
		{"implicit mode against starttls server fails", false, "implicit", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, pool, port := smtptest.Start(t, tc.serverTLS)
			cfg := &config.EmailSMTPConfig{
				SMTPServerHOST:      "localhost",
				SMTPServerPORT:      port,
				SMTPServerTLSMode:   tc.mode,
				SMTPServerAccessKey: "api_token",
				SMTPServerSecretKey: "s3cret",
			}
			cl, err := NewClient(nil, cfg, nil, nil, WithRootCAs(pool))
			require.NoError(t, err)

			mc, err := cl.createMailClient()
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			derr := mc.DialWithContext(ctx)
			if !tc.wantConnOK {
				require.Error(t, derr)
				return
			}
			require.NoError(t, derr)
			defer func() { _ = mc.Close() }()

			authed, _ := srv.Snapshot()
			require.Equal(t, []string{"\x00api_token\x00s3cret"}, authed)
		})
	}
}

func TestCreateMailClientVerifiesCertificate(t *testing.T) {
	_, _, port := smtptest.Start(t, true)
	cfg := &config.EmailSMTPConfig{
		SMTPServerHOST:    "localhost",
		SMTPServerPORT:    port,
		SMTPServerTLSMode: "implicit",
	}
	// No RootCAs injected: the self-signed cert must be rejected.
	cl, err := NewClient(nil, cfg, nil, nil)
	require.NoError(t, err)
	mc, err := cl.createMailClient()
	require.NoError(t, err)
	require.Error(t, mc.DialWithContext(t.Context()))
}
