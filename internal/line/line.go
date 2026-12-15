// SPDX-License-Identifier: MIT

// Package line is the transport of the FT 1.2 tools (iec101ctl, iec102ctl, iec103ctl): the
// byte stream of IEC 60870-5-1 FT 1.2 on a serial port, or over one TCP connection to a
// terminal server (serial device server) that passes the line through unchanged, as the
// interop images of otfabric/iec60870-5-interop carry it (port 2401).
package line

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	serial "github.com/otfabric/go-serial"
)

// DefaultPort is the TCP port of a line carried over TCP, the one of the interop images of
// otfabric/iec60870-5-interop. A terminal server may use any other.
const DefaultPort = 2401

// URL schemes accepted by --url.
const (
	SchemeTCP    = "tcp"
	SchemeSerial = "serial"
)

// Target is a resolved line: a TCP address or a serial device.
type Target struct {
	Host   string
	Port   uint16
	Device string
}

// Serial reports whether t is a serial port.
func (t Target) Serial() bool { return t.Device != "" }

// Addr returns host:port of a TCP target, or the device of a serial one.
func (t Target) Addr() string {
	if t.Serial() {
		return t.Device
	}
	return net.JoinHostPort(t.Host, strconv.Itoa(int(t.Port)))
}

// String returns the target as a URL, the form used in output ("tcp://host:2401",
// "serial:///dev/ttyUSB0", "serial://COM3").
func (t Target) String() string {
	if t.Serial() {
		return SchemeSerial + "://" + t.Device
	}
	return SchemeTCP + "://" + t.Addr()
}

// ParseURL parses tcp://host[:port] or serial:///dev/ttyUSB0 (serial://COM3 on Windows). A
// missing port is 2401.
func ParseURL(raw string) (Target, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Target{}, fmt.Errorf("invalid URL %q: %w", raw, err)
	}
	switch strings.ToLower(u.Scheme) {
	case SchemeTCP:
	case SchemeSerial:
		if u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.Port() != "" {
			return Target{}, fmt.Errorf("invalid URL %q: a serial URL names the device only (serial:///dev/ttyUSB0); set the line with --baud, --data-bits, --parity and --stop-bits", raw)
		}
		dev := u.Host + u.Path
		if dev == "" || dev == "/" {
			return Target{}, fmt.Errorf("invalid URL %q: missing device (use serial:///dev/ttyUSB0 or serial://COM3)", raw)
		}
		return Target{Device: dev}, nil
	case "":
		return Target{}, fmt.Errorf("invalid URL %q: missing scheme (use tcp://host:port or serial:///dev/ttyUSB0)", raw)
	default:
		return Target{}, fmt.Errorf("invalid URL %q: unsupported scheme %q (use tcp or serial)", raw, u.Scheme)
	}
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return Target{}, fmt.Errorf("invalid URL %q: only scheme, host and port are allowed", raw)
	}
	t := Target{Host: u.Hostname(), Port: DefaultPort}
	if t.Host == "" {
		return Target{}, fmt.Errorf("invalid URL %q: missing host", raw)
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return Target{}, fmt.Errorf("invalid URL %q: port must be 1-65535", raw)
		}
		t.Port = uint16(n)
	}
	return t, nil
}

// Resolve returns the line a client command uses: --url, or --ip with --port (2401 when
// 0). The two are mutually exclusive and one is required; what names the station is the
// noun of the error ("station", "meter", "device").
func Resolve(rawURL, ip string, port uint16, what string) (Target, error) {
	rawURL, ip = strings.TrimSpace(rawURL), strings.TrimSpace(ip)
	switch {
	case rawURL != "" && ip != "":
		return Target{}, errors.New("--url and --ip are mutually exclusive")
	case rawURL != "":
		return ParseURL(rawURL)
	case ip != "":
		if port == 0 {
			port = DefaultPort
		}
		return Target{Host: ip, Port: port}, nil
	default:
		return Target{}, fmt.Errorf("no %s given: set --url (tcp://host:port or serial:///dev/ttyUSB0) or --ip", what)
	}
}

// Settings are the character format of a serial line. Zero values select FT 1.2's: 9600
// baud, 8 data bits, even parity, 1 stop bit (IEC 60870-5-1 6.2.4.2). On a TCP target they
// do not apply: a terminal server sets its own line.
type Settings struct {
	Baud     uint32
	DataBits uint8
	Parity   string
	StopBits uint8
}

// ParityValues lists the values of --parity.
func ParityValues() []string { return []string{"even", "odd", "none"} }

// SerialConfig returns the go-serial configuration of device with the line settings s.
func SerialConfig(device string, s Settings) (serial.Config, error) {
	out := serial.Config{Address: device, BaudRate: serial.BaudRate(s.Baud), DataBits: serial.DataBits(s.DataBits), StopBits: serial.StopBits(s.StopBits)}
	switch strings.ToLower(strings.TrimSpace(s.Parity)) {
	case "", "even", "e":
		out.Parity = serial.ParityEven
	case "odd", "o":
		out.Parity = serial.ParityOdd
	case "none", "n":
		out.Parity = serial.ParityNone
	default:
		return out, fmt.Errorf("invalid --parity %q: use even, odd or none", s.Parity)
	}
	if err := out.Validate(); err != nil {
		return out, fmt.Errorf("serial line: %w", err)
	}
	return out, nil
}

// CheckSettings validates s without opening anything.
func CheckSettings(s Settings) error {
	_, err := SerialConfig("check", s)
	return err
}

// OpenSerial opens a serial port; tests replace it.
var OpenSerial = func(c *serial.Config) (io.ReadWriteCloser, error) { return serial.Open(c) }

// Dial opens the line of t: a TCP connection within timeout, or the serial port with s.
func Dial(ctx context.Context, t Target, s Settings, timeout time.Duration) (io.ReadWriteCloser, error) {
	if t.Serial() {
		sc, err := SerialConfig(t.Device, s)
		if err != nil {
			return nil, err
		}
		p, err := OpenSerial(&sc)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", t.Device, err)
		}
		return p, nil
	}
	d := net.Dialer{Timeout: timeout}
	return d.DialContext(ctx, "tcp", t.Addr())
}

// Conn is one line a server serves: its stream and the name of the peer.
type Conn struct {
	io.ReadWriteCloser
	Remote string
}

// BusyGrace is how long a connection that arrives while another is served waits for that
// one to end before it is refused. A controlling station that closes its connection and
// opens the next one at once (one command after another) must not find the line busy
// while the station is still tearing the first one down.
var BusyGrace = 500 * time.Millisecond

// MaxWaiting is how many connections wait for the line at once, each up to BusyGrace. A
// connection that arrives while that many wait is closed at once and reported busy.
const MaxWaiting = 4

// The pause after a failed accept: it doubles from acceptPauseMin up to acceptPauseMax
// while accepts fail, as net/http does.
const (
	acceptPauseMin = 5 * time.Millisecond
	acceptPauseMax = time.Second
)

// JoinTimeout bounds how long Serve waits, once it stops accepting, for the connection
// being served and the connections that wait for the line, and then for the reports still
// queued. A variable for the tests.
var JoinTimeout = 5 * time.Second

// reportQueue is how many refused connections and failed accepts wait to be reported.
const reportQueue = 64

// Option configures Serve.
type Option func(*serveOptions)

type serveOptions struct {
	unreported func(n int64)
	abandoned  func(n int)
}

// WithUnreported is told the number of refused connections and failed accepts that were
// not reported, because the reports did not keep up; it is called before the next report,
// or when Serve stops.
func WithUnreported(f func(n int64)) Option { return func(o *serveOptions) { o.unreported = f } }

// WithAbandoned is told, before Serve returns, how many of its goroutines (the connection
// being served, those that wait for the line, the reporter) did not end within
// JoinTimeout; Serve returns without them.
func WithAbandoned(f func(n int)) Option { return func(o *serveOptions) { o.abandoned = f } }

// report is a refused connection (remote) or a failed accept (err), and the number of
// reports dropped just before it.
type report struct {
	remote  string
	err     error
	dropped int64
}

// Serve accepts connections on l and runs handle for one at a time, as a serial line has
// one controlling station: a connection that arrives while one is served waits up to
// BusyGrace for it to end, and is then closed and reported to busy (which may be nil). At
// most MaxWaiting connections wait; a further one is closed at once and reported to busy.
//
// An accept that fails while l is open (the process has no file descriptor left, a peer
// reset its connection before it was accepted) is reported to failed (which may be nil),
// and Serve accepts again after a pause that grows from 5 ms to 1 s.
//
// busy and failed run on a goroutine of their own, never on the accept loop: a report
// that finds reportQueue reports waiting is dropped and counted (WithUnreported). Serve
// returns when ctx ends or l is closed, after the connection being served has ended and
// the reports were delivered, waiting for each at most JoinTimeout (WithAbandoned); it
// closes l.
func Serve(ctx context.Context, l net.Listener, handle func(ctx context.Context, c Conn), busy func(remote string), failed func(err error), opts ...Option) error {
	var o serveOptions
	for _, f := range opts {
		f(&o)
	}
	// free holds one token while no connection is served.
	free := make(chan struct{}, 1)
	free <- struct{}{}
	// waiting holds one token for each connection that waits for the line.
	waiting := make(chan struct{}, MaxWaiting)
	var (
		wg      sync.WaitGroup
		active  atomic.Int32 // the goroutines of wg that have not ended
		pending atomic.Int64 // reports dropped since the last one queued
	)
	// The reporter runs only when there is something to report to.
	var reports chan report
	stopReports, reporterDone := make(chan struct{}), make(chan struct{})
	if busy != nil || failed != nil {
		reports = make(chan report, reportQueue)
		go reportLoop(reports, stopReports, reporterDone, busy, failed, o.unreported, &pending)
	} else {
		close(reporterDone)
	}
	notify := func(r report) {
		if reports == nil {
			return
		}
		r.dropped = pending.Swap(0)
		select {
		case reports <- r:
		default:
			pending.Add(r.dropped + 1)
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer func() {
		_ = l.Close()
		stop()
		// Wait for the goroutines of the connections, then for the reports, each at most
		// JoinTimeout.
		joined := make(chan struct{})
		go func() {
			wg.Wait()
			close(joined)
		}()
		abandoned := 0
		if !waitFor(joined, JoinTimeout) {
			abandoned = int(active.Load())
		}
		close(stopReports)
		if !waitFor(reporterDone, JoinTimeout) {
			abandoned++
		}
		if abandoned > 0 && o.abandoned != nil {
			o.abandoned(abandoned)
		}
	}()
	var pause time.Duration
	for {
		nc, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			notify(report{err: err})
			pause = min(max(2*pause, acceptPauseMin), acceptPauseMax)
			t := time.NewTimer(pause)
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				return nil
			}
			continue
		}
		pause = 0
		remote := nc.RemoteAddr().String()
		select {
		case waiting <- struct{}{}:
		default:
			// Reported before the close, so that a peer which sees the close knows its
			// refusal is reported (queued or counted as dropped).
			notify(report{remote: remote})
			_ = nc.Close()
			continue
		}
		wg.Add(1)
		active.Add(1)
		go func() {
			defer wg.Done()
			defer active.Add(-1)
			wait := time.NewTimer(BusyGrace)
			defer wait.Stop()
			select {
			case <-free:
				<-waiting
			case <-wait.C:
				<-waiting
				notify(report{remote: remote})
				_ = nc.Close()
				return
			case <-ctx.Done():
				<-waiting
				_ = nc.Close()
				return
			}
			defer func() { free <- struct{}{} }()
			defer func() { _ = nc.Close() }()
			cctx, cancel := context.WithCancel(ctx)
			defer cancel()
			closeOnEnd := context.AfterFunc(cctx, func() { _ = nc.Close() })
			defer closeOnEnd()
			handle(cctx, Conn{ReadWriteCloser: nc, Remote: remote})
		}()
	}
}

// reportLoop runs busy and failed for the reports, and unreported for the reports dropped
// before them, until stop is closed; then it reports what is queued and what was dropped
// after it, and closes done.
func reportLoop(reports <-chan report, stop <-chan struct{}, done chan<- struct{}, busy func(string), failed func(error), unreported func(int64), pending *atomic.Int64) {
	defer close(done)
	deliver := func(r report) {
		if r.dropped > 0 && unreported != nil {
			unreported(r.dropped)
		}
		switch {
		case r.err != nil && failed != nil:
			failed(r.err)
		case r.err == nil && busy != nil:
			busy(r.remote)
		}
	}
	for {
		select {
		case r := <-reports:
			deliver(r)
		case <-stop:
			for {
				select {
				case r := <-reports:
					deliver(r)
				default:
					if n := pending.Swap(0); n > 0 && unreported != nil {
						unreported(n)
					}
					return
				}
			}
		}
	}
}

// waitFor waits at most d for ch to be closed, and reports whether it was.
func waitFor(ch <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
		return false
	}
}
