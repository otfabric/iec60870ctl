// SPDX-License-Identifier: MIT

package line

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestC08LineServeBusyReporterBlocks: the report of a refused connection does not return
// (the event log waits for a stdout that takes nothing). The accept loop goes on: a further
// connection beyond the ones that wait is still closed at once, and once ctx ends Serve
// returns within its bound.
func TestC08LineServeBusyReporterBlocks(t *testing.T) {
	old := BusyGrace
	BusyGrace = time.Minute // the waiting connections wait for the whole test
	t.Cleanup(func() { BusyGrace = old })

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(gate) }) })
	blocked := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, l, func(ctx context.Context, _ Conn) {
			served <- struct{}{}
			<-ctx.Done()
		}, func(string) {
			select {
			case blocked <- struct{}{}:
			default:
			}
			<-gate
		}, nil)
	}()
	dial := func() net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	closedAtOnce := func(c net.Conn) error {
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, err := c.Read(make([]byte, 1))
		if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			return errors.New("not closed")
		}
		return nil
	}
	dial()
	<-served
	for range MaxWaiting {
		dial()
	}
	// The first refusal: its report blocks.
	if err := closedAtOnce(dial()); err != nil {
		t.Fatalf("the first connection beyond the waiting ones: %v", err)
	}
	select {
	case <-blocked:
	case <-time.After(10 * time.Second):
		t.Fatal("the refusal was not reported")
	}
	// The accept loop does not wait for the report.
	for i := range 3 {
		if err := closedAtOnce(dial()); err != nil {
			t.Fatalf("connection %d beyond the waiting ones while the report blocks: %v", i+2, err)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Serve did not return while the report blocks")
	}
}

// Reports that do not fit in the queue are counted and told to WithUnreported, before the
// next report and when Serve stops; goroutines that do not end within JoinTimeout are
// told to WithAbandoned, and Serve returns without them.
func TestServeUnreportedAndAbandoned(t *testing.T) {
	oldGrace, oldJoin := BusyGrace, JoinTimeout
	BusyGrace, JoinTimeout = time.Minute, 100*time.Millisecond
	t.Cleanup(func() { BusyGrace, JoinTimeout = oldGrace, oldJoin })

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gate, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	blocked := make(chan struct{}, 1)
	var mu sync.Mutex
	var busy, unreported, abandoned int64
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, l, func(context.Context, Conn) {
			served <- struct{}{}
			<-release // ends neither with ctx nor with the connection
		}, func(string) {
			select {
			case blocked <- struct{}{}:
				<-gate
			default:
			}
			mu.Lock()
			busy++
			mu.Unlock()
		}, nil, WithUnreported(func(n int64) {
			mu.Lock()
			unreported += n
			mu.Unlock()
		}), WithAbandoned(func(n int) { abandoned = int64(n) }))
	}()
	conns := []net.Conn{}
	dial := func() net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		return c
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	dial()
	<-served
	for range MaxWaiting {
		dial()
	}
	const refused = reportQueue + 10
	for range refused {
		c := dial()
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		_, _ = c.Read(make([]byte, 1))
	}
	<-blocked
	close(gate)
	// Once the queue is delivered, the next report is preceded by the count of those
	// dropped.
	deadline := time.Now().Add(10 * time.Second)
	for {
		mu.Lock()
		n := busy
		mu.Unlock()
		if n == reportQueue+1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d reports delivered, want %d", n, reportQueue+1)
		}
		time.Sleep(time.Millisecond)
	}
	c := dial()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, _ = c.Read(make([]byte, 1))
	for {
		mu.Lock()
		n, u := busy, unreported
		mu.Unlock()
		if n == reportQueue+2 {
			if u != refused-reportQueue-1 {
				t.Errorf("%d unreported before the next report, want %d", u, refused-reportQueue-1)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d reports delivered, want %d", n, reportQueue+2)
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return")
	}
	mu.Lock()
	defer mu.Unlock()
	if busy+unreported != refused+1 || unreported == 0 {
		t.Errorf("%d reported and %d unreported, want %d together, some unreported", busy, unreported, refused+1)
	}
	if abandoned != 1 {
		t.Errorf("abandoned %d, want the connection served", abandoned)
	}
}

// Without busy and failed no reporter runs, and a connection beyond those that wait for
// the line is still closed at once.
func TestServeWithoutReports(t *testing.T) {
	old := BusyGrace
	BusyGrace = time.Minute
	t.Cleanup(func() { BusyGrace = old })
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, l, func(ctx context.Context, _ Conn) {
			served <- struct{}{}
			<-ctx.Done()
		}, nil, nil)
	}()
	var conns []net.Conn
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for i := range MaxWaiting + 2 {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		if i == 0 {
			<-served
		}
	}
	last := conns[len(conns)-1]
	_ = last.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := last.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a connection beyond the waiting ones: %v, want closed", err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return")
	}
}

// Reports dropped after the last one queued are told to WithUnreported when Serve stops.
func TestReportLoopCountsAtTheEnd(t *testing.T) {
	reports, stop, done := make(chan report, 1), make(chan struct{}), make(chan struct{})
	var pending atomic.Int64
	pending.Store(3)
	var told int64
	close(stop)
	reportLoop(reports, stop, done, func(string) {}, nil, func(n int64) { told += n }, &pending)
	if told != 3 {
		t.Errorf("told %d unreported, want 3", told)
	}
	select {
	case <-done:
	default:
		t.Error("done is not closed")
	}
}
