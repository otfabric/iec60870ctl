// SPDX-License-Identifier: MIT

package station

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/iec60870ctl/internal/eventq"
	"github.com/otfabric/iec60870ctl/internal/iec101ctl/config"
	"github.com/otfabric/iec60870ctl/internal/iec101ctl/types"
	"github.com/otfabric/iec60870ctl/internal/line"
)

// lockedTrace is a trace writer the station and the test share.
type lockedTrace struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedTrace) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedTrace) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// TestC08BlockingEventLog: while the event log waits for its output, the station still
// listens, serves one controlling station, refuses the connections that wait for the line,
// and stops within its bounds, naming the events it did not write.
func TestC08BlockingEventLog(t *testing.T) {
	drain, join := eventq.DrainTimeout, line.JoinTimeout
	eventq.DrainTimeout, line.JoinTimeout = 200*time.Millisecond, 2*time.Second
	defer func() { eventq.DrainTimeout, line.JoinTimeout = drain, join }()
	gate := make(chan struct{})
	defer close(gate)
	log := func(types.ServerEvent) { <-gate } // an output that takes nothing
	cfg := config.ServerConfig{LinkConfig: config.DefaultLink(), Listen: "127.0.0.1", Port: blockingLogPort(t)}
	var trace lockedTrace
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, &cfg, log, &trace, func(a net.Addr) { addr <- a.String() }) }()
	var a string
	select {
	case a = <-addr:
	case <-time.After(5 * time.Second):
		t.Fatal("the station does not listen while its event log waits for the output")
	}
	// One connection is served; the others wait for the line and are refused.
	conns := make([]net.Conn, 0, line.MaxWaiting+3)
	for range line.MaxWaiting + 3 {
		c, err := net.Dial("tcp", a)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		conns = append(conns, c)
	}
	closed := make(chan bool, len(conns))
	for _, c := range conns {
		go func() {
			_ = c.SetReadDeadline(time.Now().Add(line.BusyGrace + 3*time.Second))
			_, err := c.Read(make([]byte, 1))
			closed <- err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
		}()
	}
	refused := 0
	for range conns {
		if <-closed {
			refused++
		}
	}
	if refused < len(conns)-1 {
		t.Fatalf("%d of the %d connections that wait for the line were refused while the event log waits", refused, len(conns)-1)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run does not return while its event log waits for the output")
	}
	if got := trace.String(); !strings.Contains(got, "events not written: the output did not keep up") {
		t.Errorf("the events not written are not named: %q", got)
	}
}

func TestEventLogReports(t *testing.T) {
	next := types.ServerEvent{Timestamp: "2026-12-04T00:00:00.000Z", Event: "connected"}
	if e := droppedEvents(3, &next); e.Event != "log-dropped" || e.Timestamp != next.Timestamp || !strings.HasPrefix(e.Detail, "3 events not written") {
		t.Errorf("before an event: %+v", e)
	}
	if e := droppedEvents(2, nil); e.Event != "log-dropped" || e.Timestamp == "" || !strings.HasPrefix(e.Detail, "2 events not written") {
		t.Errorf("at the end: %+v", e)
	}
	var end serveEnd
	if end.detail() != "" {
		t.Errorf("nothing abandoned: %q", end.detail())
	}
	end.setAbandoned(2)
	if d := end.detail(); !strings.HasPrefix(d, "2 goroutines of the line did not stop within") {
		t.Errorf("abandoned: %q", d)
	}
	var got []types.ServerEvent
	cfg := config.ServerConfig{LinkConfig: config.DefaultLink(), Listen: "127.0.0.1", Port: blockingLogPort(t)}
	st, err := build(&cfg, func(e types.ServerEvent) { got = append(got, e) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	st.unreported(7)
	if len(got) != 1 || got[0].Event != "busy" || !strings.HasPrefix(got[0].Detail, "7 refused connections and failed accepts not reported") {
		t.Errorf("unreported: %+v", got)
	}
	st.acceptFailed(errors.New("too many open files"))
	if len(got) != 2 || got[1].Event != "busy" || got[1].Detail != "accept failed: too many open files; accepting again" {
		t.Errorf("accept failed: %+v", got)
	}
}

func blockingLogPort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return uint16(ln.Addr().(*net.TCPAddr).Port) //nolint:gosec // a port number
}
