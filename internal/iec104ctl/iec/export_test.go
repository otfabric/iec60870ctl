// SPDX-License-Identifier: MIT

package iec

import (
	"context"
	"io"

	"github.com/otfabric/go-iec60870-5/iec104/client"
	"github.com/otfabric/iec60870ctl/internal/iec104ctl/config"
)

// SetMonitorReconnect sets the backoff of the monitor's reconnection for a test of package
// iec_test, and returns a function that restores it.
func SetMonitorReconnect(r client.Reconnect) (restore func()) {
	old := monitorReconnect
	monitorReconnect = r
	return func() { monitorReconnect = old }
}

// OnMonitorSession calls f with the session of the monitor once Dial has connected it, as
// part of the dial, so that a test of package iec_test can follow the monitor's own
// connections or act before the monitor goes on. An error of f fails the dial with it. It
// returns a function that restores the dial.
func OnMonitorSession(f func(ctx context.Context, s *Session) error) (restore func()) {
	old := monitorDial
	monitorDial = func(ctx context.Context, cfg *config.ConnConfig, trace io.Writer, opened func(*Session), extra ...client.Option) (*Session, error) {
		s, err := old(ctx, cfg, trace, opened, extra...)
		if err != nil {
			return nil, err
		}
		if err := f(ctx, s); err != nil {
			_ = s.Close()
			return nil, err
		}
		return s, nil
	}
	return func() { monitorDial = old }
}
