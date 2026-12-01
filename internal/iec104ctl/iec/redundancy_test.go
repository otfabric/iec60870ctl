// SPDX-License-Identifier: MIT

package iec_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	iec104 "github.com/otfabric/go-iec60870-5/iec104"
	"github.com/otfabric/iec60870ctl/internal/errs"
	"github.com/otfabric/iec60870ctl/internal/iec104ctl/config"
	"github.com/otfabric/iec60870ctl/internal/iec104ctl/iec"
	"github.com/otfabric/iec60870ctl/internal/iec104ctl/stationtest"
	"github.com/otfabric/iec60870ctl/internal/iec104ctl/types"
)

// With --standby-url and --no-reconnect, client monitor goes on when the active connection
// is lost while a standby is established, and ends with exit 4 when no connection of the
// redundancy group is left.
//
// "Established" is the monitor's view, which the test reads from the monitor's session. The
// station logs "connected" when it accepts the connection, which can be before the client
// has it: a group whose active connection is lost then has no established connection,
// rightly reports none available, and the monitor rightly ends with exit 4. A test that
// waited for the station's event instead failed that way under load.
func TestMonitorGroupNoReconnect(t *testing.T) {
	a := stationtest.Start(t, stationtest.Model)
	b := stationtest.Start(t, stationtest.Model)
	stations := map[string]*stationtest.Station{a.Addr(): a, b.Addr(): b}
	sessions := make(chan *iec.Session, 1)
	defer iec.OnMonitorSession(func(_ context.Context, s *iec.Session) error { sessions <- s; return nil })()

	status := &lines{ch: make(chan string, 64)}
	cfg := &config.MonitorConfig{NoReconnect: true, ConnConfig: config.ConnConfig{
		URL: "tcp://" + a.Addr(), Standby: []string{"tcp://" + b.Addr()}, Timeout: 5000,
		LinkConfig: config.LinkConfig{T1: 2, T2: 1},
	}}
	done := make(chan error, 1)
	go func() {
		_, err := iec.Monitor(context.Background(), cfg, status, func(*types.Point) error { return nil })
		done <- err
	}()
	var s *iec.Session
	select {
	case s = <-sessions:
	case err := <-done:
		t.Fatalf("monitor ended before it was connected: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("monitor did not connect")
	}
	g := s.Group()
	if g == nil {
		t.Fatal("the session has no redundancy group")
	}
	// Every connection of the group established on the monitor's side, one of them active.
	established := func() bool {
		ready := g.Active() != nil
		for _, c := range g.Clients() {
			st := c.State()
			ready = ready && (st == iec104.StateStopped || st == iec104.StateStarted)
		}
		return ready
	}
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	deadline := time.After(10 * time.Second)
	for !established() {
		select {
		case <-poll.C:
		case <-deadline:
			t.Fatal("the connections of the group were not established")
		}
	}
	active := g.Active().Addr()
	var standby string
	for addr := range stations {
		if addr != active {
			standby = addr
		}
	}

	_ = stations[active].Close()
	waitFor(t, status.ch, 10*time.Second, "the switchover", func(l string) bool {
		if strings.Contains(l, "no connection of the redundancy group is available") {
			t.Fatalf("the group reported no connection although the standby was established: %s", l)
		}
		return l == "monitor: switchover: data transfer on tcp://"+standby
	})
	select {
	case err := <-done:
		t.Fatalf("monitor ended when the standby took over: %v", err)
	default:
	}

	_ = stations[standby].Close()
	select {
	case err := <-done:
		var e *errs.Error
		if !errors.As(err, &e) || errs.ExitCodeForKind(e.Kind) != 4 {
			t.Fatalf("error %v, want one of exit code 4", err)
		}
		// The group goes on reconnecting (the monitor ends all the same): its recovery is
		// in progress, in the error and in the status line.
		r, ok := errors.AsType[errs.RecoveryError](err)
		if !ok || !inProgress[r.Recovery()] {
			t.Errorf("recovery of the error: %v", err)
		}
		waitFor(t, status.ch, time.Second, "the recovery state", func(l string) bool {
			return l == "monitor: switchover: no connection of the redundancy group is available; recovery: "+r.Recovery()+" (in progress)"
		})
	case <-time.After(10 * time.Second):
		t.Fatal("monitor did not end when the group was lost")
	}
}

// inProgress are the names of the recovery states of a group that is still recovering.
var inProgress = map[string]bool{"takeover": true, "authenticating": true, "connecting": true, "waiting": true}

// With --standby-url and --no-reconnect, a group that loses every connection before the
// monitor's Dial has returned ends the monitor at once, with exit 4. Dial can be that late:
// the group's Connect looks for an active connection every 10 ms and misses one that is
// lost in between, and then waits for the next one until --timeout. The monitor waited
// with it, although the group had reported that no connection was left.
func TestMonitorGroupLostWhileDialing(t *testing.T) {
	a := stationtest.Start(t, stationtest.Model)
	b := stationtest.Start(t, stationtest.Model)
	status := &lines{ch: make(chan string, 64)}
	// The group is lost while Dial has not returned: the dial waits for the monitor to stop.
	defer iec.OnMonitorSession(func(ctx context.Context, s *iec.Session) error {
		_ = a.Close()
		_ = b.Close()
		select {
		case <-ctx.Done():
			return iec.WrapError(ctx.Err())
		case <-time.After(10 * time.Second):
			return errors.New("the monitor was not stopped when the group was lost")
		}
	})()
	cfg := &config.MonitorConfig{NoReconnect: true, ConnConfig: config.ConnConfig{
		URL: "tcp://" + a.Addr(), Standby: []string{"tcp://" + b.Addr()}, Timeout: 30000,
		LinkConfig: config.LinkConfig{T1: 2, T2: 1},
	}}
	_, err := iec.Monitor(context.Background(), cfg, status, func(*types.Point) error { return nil })
	var e *errs.Error
	if !errors.As(err, &e) || errs.ExitCodeForKind(e.Kind) != 4 || !errors.Is(err, iec104.ErrConnectionLost) {
		t.Fatalf("error %v, want the lost group (exit 4)", err)
	}
	if r, ok := errors.AsType[errs.RecoveryError](err); !ok || !inProgress[r.Recovery()] {
		t.Errorf("recovery of the error: %v", err)
	}
}
