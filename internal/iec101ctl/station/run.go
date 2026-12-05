// SPDX-License-Identifier: MIT

package station

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/otfabric/iec60870ctl/internal/errs"
	"github.com/otfabric/iec60870ctl/internal/eventq"
	"github.com/otfabric/iec60870ctl/internal/iec101ctl/config"
	"github.com/otfabric/iec60870ctl/internal/iec101ctl/iec"
	"github.com/otfabric/iec60870ctl/internal/iec101ctl/types"
	"github.com/otfabric/iec60870ctl/internal/line"
)

func defaultLink() config.LinkConfig { return config.DefaultLink() }

// LoadModel returns the model of cfg: the file --config names, or the built-in demo.
func LoadModel(cfg *config.ServerConfig) (*Model, error) {
	if cfg.Config == "" {
		return Demo(), nil
	}
	return Load(cfg.Config)
}

// Check validates the configuration of `server start`, the model included.
func Check(cfg *config.ServerConfig) error {
	_, err := build(cfg, nil, nil)
	return err
}

func build(cfg *config.ServerConfig, log func(types.ServerEvent), trace io.Writer) (*Station, error) {
	m, err := LoadModel(cfg)
	if err != nil {
		return nil, err
	}
	l, err := iec.LinkParams(cfg.LinkConfig)
	if err != nil {
		return nil, err
	}
	l.Params.Link.SingleCharAck = cfg.SingleCharAck
	if strings.TrimSpace(cfg.Serial) != "" {
		if strings.TrimSpace(cfg.Listen) != "" || cfg.Port != 0 {
			return nil, errors.New("--serial and --listen/--port are mutually exclusive")
		}
		if err := line.CheckSettings(iec.Settings(cfg.LineConfig)); err != nil {
			return nil, err
		}
	}
	opts := Options{Link: l, NoEndOfInit: cfg.NoEndOfInit, Log: log}
	if cfg.Debug && trace != nil {
		opts.Trace = trace
	}
	return New(m, opts)
}

// listenAddr returns the address `server start` listens on.
func listenAddr(cfg *config.ServerConfig) string {
	port := cfg.Port
	if port == 0 {
		port = line.DefaultPort
	}
	return net.JoinHostPort(strings.TrimSpace(cfg.Listen), strconv.Itoa(int(port)))
}

// Run serves the station of cfg until ctx ends or the duration of cfg has passed: on TCP,
// one controlling station at a time as a terminal server carries one line, or on a serial
// port. Every event goes to log and, with --debug, every frame to trace; ready, when not
// nil, is called with the address once the station listens (nil for a serial port).
//
// The events are written by a goroutine of their own (eventq): the station never waits
// for log. Events that do not fit in its queue are dropped and reported by a "log-dropped"
// event, and their number is written to trace when Run returns.
func Run(ctx context.Context, cfg *config.ServerConfig, log func(types.ServerEvent), trace io.Writer, ready func(net.Addr)) error {
	if log != nil {
		q := eventq.New(log, droppedEvents)
		log = q.Add
		defer func() {
			if n := q.Close(); n > 0 && trace != nil {
				_, _ = fmt.Fprintf(trace, "iec101ctl: %d events not written: the output did not keep up\n", n)
			}
		}()
	}
	st, err := build(cfg, log, trace)
	if err != nil {
		return errs.InvalidInput(errs.CodeInvalidConfig, err.Error(), err)
	}
	if cfg.Duration != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.Duration)*time.Second)
		defer cancel()
	}
	if dev := strings.TrimSpace(cfg.Serial); dev != "" {
		return runSerial(ctx, st, dev, iec.Settings(cfg.LineConfig), ready)
	}
	ln, err := net.Listen("tcp", listenAddr(cfg))
	if err != nil {
		return errs.New(errs.KindTransport, errs.CodeListenFailed, fmt.Sprintf("cannot listen: %v", err), err)
	}
	if ready != nil {
		ready(ln.Addr())
	}
	sctx, stop := context.WithCancel(ctx)
	st.Simulate(sctx)
	defer func() {
		stop()
		st.Wait()
	}()
	st.event(types.ServerEvent{Event: "listening", Detail: fmt.Sprintf("%s, %s", ln.Addr(), st.Describe())})
	var end serveEnd
	err = line.Serve(ctx, ln,
		func(ctx context.Context, c line.Conn) { _ = st.ServeLine(ctx, c, c.Remote) },
		func(remote string) {
			st.event(types.ServerEvent{Event: "busy", Remote: remote, Detail: "refused: a line has one controlling station"})
		},
		st.acceptFailed,
		line.WithUnreported(st.unreported),
		line.WithAbandoned(end.setAbandoned))
	if err != nil {
		return errs.New(errs.KindTransport, errs.CodeListenFailed, fmt.Sprintf("server stopped: %v", err), err)
	}
	st.event(types.ServerEvent{Event: "stopping", Detail: end.detail()})
	return nil
}

// droppedEvents is the event that reports n events the output did not keep up with,
// written before next (nil when the station stops).
func droppedEvents(n int64, next *types.ServerEvent) types.ServerEvent {
	e := types.ServerEvent{Event: "log-dropped", Detail: fmt.Sprintf("%d events not written: the output did not keep up", n)}
	if next != nil {
		e.Timestamp = next.Timestamp
	} else {
		e.Timestamp = time.Now().UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	return e
}

// acceptFailed logs an accept that failed, after which the line accepts again.
func (st *Station) acceptFailed(err error) {
	st.event(types.ServerEvent{Event: "busy", Detail: fmt.Sprintf("accept failed: %v; accepting again", err)})
}

// unreported logs that n refused connections and failed accepts were not reported.
func (st *Station) unreported(n int64) {
	st.event(types.ServerEvent{Event: "busy", Detail: fmt.Sprintf("%d refused connections and failed accepts not reported: the reports did not keep up", n)})
}

// serveEnd keeps what line.Serve reports as it stops.
type serveEnd struct{ abandoned int }

func (e *serveEnd) setAbandoned(n int) { e.abandoned = n }

// detail is the detail of "stopping": the goroutines of the line that did not end.
func (e *serveEnd) detail() string {
	if e.abandoned == 0 {
		return ""
	}
	return fmt.Sprintf("%d goroutines of the line did not stop within %s and are abandoned", e.abandoned, line.JoinTimeout)
}

// runSerial serves the station on a serial port until ctx ends or the port fails.
func runSerial(ctx context.Context, st *Station, dev string, s line.Settings, ready func(net.Addr)) error {
	t := line.Target{Device: dev}
	port, err := line.Dial(ctx, t, s, 0)
	if err != nil {
		return errs.New(errs.KindTransport, errs.CodeTransportConnectFailed, fmt.Sprintf("connection error: %v", err), err)
	}
	if ready != nil {
		ready(nil)
	}
	sctx, stop := context.WithCancel(ctx)
	st.Simulate(sctx)
	defer func() {
		stop()
		st.Wait()
	}()
	st.event(types.ServerEvent{Event: "listening", Detail: fmt.Sprintf("%s, %s", t, st.Describe())})
	if err := st.ServeLine(ctx, port, t.String()); err != nil {
		return errs.New(errs.KindTransport, errs.CodeConnectionLost, fmt.Sprintf("connection error: %s: %v", t, err), err)
	}
	st.event(types.ServerEvent{Event: "stopping"})
	return nil
}
