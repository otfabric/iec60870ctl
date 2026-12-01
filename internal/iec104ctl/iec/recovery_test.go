// SPDX-License-Identifier: MIT

package iec

import (
	"errors"
	"testing"

	iec104 "github.com/otfabric/go-iec60870-5/iec104"
	"github.com/otfabric/go-iec60870-5/iec104/client"
	"github.com/otfabric/iec60870ctl/internal/errs"
)

// The note of "no connection of the redundancy group is available" tells a group that is
// still recovering from one that has stopped.
func TestRecoveryNote(t *testing.T) {
	for r, want := range map[client.Recovery]string{
		client.RecoveryNotNeeded:      "recovery: not-needed (a connection has data transfer started again)",
		client.RecoveryTakeover:       "recovery: takeover (in progress)",
		client.RecoveryAuthenticating: "recovery: authenticating (in progress)",
		client.RecoveryConnecting:     "recovery: connecting (in progress)",
		client.RecoveryWaiting:        "recovery: waiting (in progress)",
		client.RecoveryStopped:        "recovery: stopped",
	} {
		if got := recoveryNote(r); got != want {
			t.Errorf("%v: %q, want %q", r, got, want)
		}
	}
	if got := recoveryName(client.RecoveryNotNeeded); got != "not-needed" {
		t.Errorf("name of not needed: %q", got)
	}
}

// Without a group, or with one that is not connected, nothing is recovered.
func TestGroupRecovery(t *testing.T) {
	if got := groupRecovery(nil); got != client.RecoveryStopped {
		t.Errorf("no group: %v", got)
	}
	g, err := client.NewGroup([]string{"127.0.0.1:1", "127.0.0.1:2"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	if got := groupRecovery(g); got != client.RecoveryStopped {
		t.Errorf("a group not connected: %v", got)
	}
}

// The lost group of --no-reconnect is a lost connection (exit 4, connection_lost) with the
// message it had before, and carries the recovery state for the JSON error object.
func TestLostGroupError(t *testing.T) {
	var err error = &lostGroupError{recovery: client.RecoveryWaiting}
	if !errors.Is(err, iec104.ErrConnectionLost) {
		t.Error("not a lost connection")
	}
	if want := iec104.ErrConnectionLost.Error() + ": no connection of the redundancy group has data transfer started"; err.Error() != want {
		t.Errorf("message %q, want %q", err.Error(), want)
	}
	wrapped := WrapError(err)
	e, ok := errs.As(wrapped)
	if !ok || errs.ExitCodeForKind(e.Kind) != 4 || e.Code != errs.CodeConnectionLost {
		t.Fatalf("wrapped: %#v", wrapped)
	}
	r, ok := errors.AsType[errs.RecoveryError](wrapped)
	if !ok || r.Recovery() != "waiting" {
		t.Errorf("recovery of the wrapped error: %v %v", r, ok)
	}
}
