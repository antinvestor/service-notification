// Package smtptest provides an in-process SMTP server for tests.
package smtptest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Server is a minimal in-process SMTP server supporting STARTTLS, implicit TLS and AUTH PLAIN.
type Server struct {
	ln       net.Listener
	tlsCfg   *tls.Config
	implicit bool

	mu       sync.Mutex
	authed   []string // decoded PLAIN payloads
	messages []string
	tlsUsed  bool
	// replies, when set, answer the end of DATA in turn instead of accepting the
	// message; "drop" closes the connection without answering.
	replies []string
}

// ReplyToData makes the server answer the next messages with these replies, in order,
// instead of accepting them ("drop" closes the connection without answering). A
// message is stored only when it is accepted.
func (s *Server) ReplyToData(replies ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies = append(s.replies, replies...)
}

func newCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

// Start serves SMTP on a loopback port; implicit selects SMTPS instead of STARTTLS. It
// returns the server, the pool trusting its certificate, and the port.
func Start(t *testing.T, implicit bool) (*Server, *x509.CertPool, int) {
	t.Helper()
	cert, pool := newCert(t)
	s := &Server{
		tlsCfg:   &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		implicit: implicit,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	s.ln = ln
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s, pool, ln.Addr().(*net.TCPAddr).Port
}

func (s *Server) serve(raw net.Conn) {
	defer func() { _ = raw.Close() }()
	_ = raw.SetDeadline(time.Now().Add(3 * time.Second))
	conn := net.Conn(raw)
	isTLS := false
	if s.implicit {
		conn = tls.Server(raw, s.tlsCfg)
		isTLS = true
	}
	r := bufio.NewReader(conn)
	w := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	w("220 localhost ESMTP")
	inData := false
	var body []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				s.mu.Lock()
				reply := "250 OK queued"
				if len(s.replies) > 0 {
					reply, s.replies = s.replies[0], s.replies[1:]
				} else {
					s.messages = append(s.messages, strings.Join(body, "\n"))
				}
				s.mu.Unlock()
				body = nil
				if reply == "drop" {
					return
				}
				w(reply)
				continue
			}
			body = append(body, line)
			continue
		}
		cmd := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			w("250-localhost")
			if !s.implicit && !isTLS {
				w("250-STARTTLS")
			}
			if isTLS {
				w("250-AUTH PLAIN")
			}
			w("250-ENHANCEDSTATUSCODES")
			w("250 8BITMIME")
		case cmd == "STARTTLS":
			if s.implicit || isTLS {
				w("503 bad sequence")
				continue
			}
			w("220 ready")
			conn = tls.Server(raw, s.tlsCfg)
			r = bufio.NewReader(conn)
			w = func(l string) { _, _ = conn.Write([]byte(l + "\r\n")) }
			isTLS = true
		case strings.HasPrefix(cmd, "AUTH PLAIN"):
			if !isTLS {
				w("538 encryption required")
				continue
			}
			parts := strings.Fields(line)
			if len(parts) < 3 {
				w("501 syntax")
				continue
			}
			dec, derr := base64.StdEncoding.DecodeString(parts[2])
			if derr != nil {
				w("501 bad base64")
				continue
			}
			s.mu.Lock()
			s.authed = append(s.authed, string(dec))
			s.tlsUsed = true
			s.mu.Unlock()
			w("235 authenticated")
		case strings.HasPrefix(cmd, "MAIL FROM"), strings.HasPrefix(cmd, "RCPT TO"), cmd == "RSET", cmd == "NOOP":
			w("250 OK")
		case cmd == "DATA":
			inData = true
			w("354 go")
		case cmd == "QUIT":
			w("221 bye")
			return
		default:
			w("502 unsupported")
		}
	}
}

// Snapshot returns the decoded AUTH PLAIN payloads and the message data received so far.
func (s *Server) Snapshot() (authed, messages []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.authed...), append([]string(nil), s.messages...)
}
