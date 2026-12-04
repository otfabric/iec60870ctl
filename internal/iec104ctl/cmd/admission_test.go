// SPDX-License-Identifier: MIT

package cmd

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/iec60870ctl/internal/iec104ctl/config"
	"github.com/otfabric/iec60870ctl/internal/iec104ctl/stationtest"
)

// listening returns the detail of the listening event of a server's event log.
func listening(t *testing.T, log *syncBuffer) string {
	t.Helper()
	for _, line := range strings.Split(log.String(), "\n") {
		if strings.Contains(line, `"event":"listening"`) {
			return line
		}
	}
	t.Fatalf("no listening event:\n%s", log.String())
	return ""
}

// Over TLS without --tls-client-ca, go-iec60870-5 gives the queued events to no
// connection, since none has a verified client certificate: the listening event says so.
// With --tls-client-ca, and without TLS, it says nothing of it.
func TestServerStartTLSWithoutClientCA(t *testing.T) {
	certs := stationtest.NewCerts(t)
	const warning = "TLS without --tls-client-ca: no connection receives the queued events"
	t.Run("without --tls-client-ca", func(t *testing.T) {
		_, log := startServer(t, "--tls-cert", certs.ServerCert, "--tls-key", certs.ServerKey)
		if l := listening(t, log); !strings.Contains(l, warning) || strings.Contains(l, "redundancy group") {
			t.Errorf("listening event %s, want %q", l, warning)
		}
	})
	t.Run("with redundancy groups", func(t *testing.T) {
		_, log := startServer(t, "--tls-cert", certs.ServerCert, "--tls-key", certs.ServerKey,
			"--redundancy-group", "scada=127.0.0.0/8")
		if l := listening(t, log); !strings.Contains(l, warning+" or takes a redundancy group over") {
			t.Errorf("listening event %s, want the redundancy groups named", l)
		}
	})
	t.Run("with --tls-client-ca", func(t *testing.T) {
		_, log := startServer(t, "--tls-cert", certs.ServerCert, "--tls-key", certs.ServerKey, "--tls-client-ca", certs.CA)
		if l := listening(t, log); strings.Contains(l, "--tls-client-ca") {
			t.Errorf("listening event %s, want no warning", l)
		}
	})
	t.Run("without TLS", func(t *testing.T) {
		_, log := startServer(t)
		if l := listening(t, log); strings.Contains(l, "TLS") {
			t.Errorf("listening event %s, want no warning", l)
		}
	})
}

// One source address holds at most its share of the connections the station is still
// admitting (go-iec60870-5 v0.14.0): one eighth of --max-sessions, at least one. Over TLS a
// connection is admitted once its handshake is done, so connections that send nothing hold
// their place; with the default of 16 sessions one address holds 2, and a third is closed
// at once.
func TestServerStartAdmissionShareOfOneAddress(t *testing.T) {
	certs := stationtest.NewCerts(t)
	port, _ := startServer(t, "--tls-cert", certs.ServerCert, "--tls-key", certs.ServerKey, "--tls-client-ca", certs.CA)
	share := config.DefaultMaxSessions / 8
	held := make([]net.Conn, 0, share)
	for range share {
		held = append(held, dialRaw(t, port))
	}
	// The held connections are being admitted: no TLS handshake has started on them.
	for _, c := range held {
		_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		var ne net.Error
		if _, err := c.Read(make([]byte, 1)); !errors.As(err, &ne) || !ne.Timeout() {
			t.Fatalf("a connection within the share: %v, want it held open", err)
		}
	}
	c := dialRaw(t, port)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := c.Read(make([]byte, 1))
	var ne net.Error
	if err == nil || (errors.As(err, &ne) && ne.Timeout()) {
		t.Fatalf("connection %d of one address while %d wait in the handshake: read %d octets, %v; want it closed at once", share+1, share, n, err)
	}
}
