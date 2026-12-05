// SPDX-License-Identifier: MIT

package station

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/otfabric/go-iec60870-5/asdu"
	"github.com/otfabric/go-iec60870-5/ft12"
	"github.com/otfabric/go-iec60870-5/iec101/server"
	"github.com/otfabric/go-iec60870-5/link"
)

// A reset that already waits on the line when the station comes up is answered, and the
// station goes on serving. The server of go-iec60870-5 v0.19.0 would read the reset before
// New has stored its link station; line.Gate holds the read back until New has returned.
// Under -race the test fails without the gate.
func TestFrameWaitingWhenTheLineComesUp(t *testing.T) {
	for _, mode := range []string{"unbalanced", "balanced"} {
		t.Run(mode, func(t *testing.T) {
			leakCheck(t)
			m, err := Parse([]byte(testModel))
			if err != nil {
				t.Fatal(err)
			}
			st, err := New(m, Options{Link: linkOf(t, mode), RetryInterval: 20 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			a, b := net.Pipe()
			defer func() { _ = a.Close() }()
			// Reset of the link, then (balanced) of the user process: each makes the
			// station queue its End of Initialization at once.
			var pending []byte
			for _, fn := range []byte{link.FuncResetLink, link.FuncResetUser} {
				f := ft12.Frame{Kind: ft12.KindFixed, Control: byte(link.PrimaryControl(fn, false, false, false)), Addr: 1}
				raw, err := f.Encode(fp)
				if err != nil {
					t.Fatal(err)
				}
				pending = append(pending, raw...)
				if mode == "unbalanced" {
					break
				}
			}
			written := make(chan error, 1)
			go func() {
				_ = a.SetWriteDeadline(time.Now().Add(2 * time.Second))
				_, err := a.Write(pending)
				written <- err
			}()
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- st.ServeLine(ctx, b, "early") }()
			frames := make(chan ft12.Frame, 64)
			go func() {
				defer close(frames)
				dec := ft12.NewDecoder(a, fp)
				for {
					f, err := dec.Next()
					if err != nil {
						return
					}
					select {
					case frames <- f:
					default: // the station's own requests (balanced) are not answered
					}
				}
			}()
			if err := <-written; err != nil {
				t.Fatalf("the waiting reset was not read: %v", err)
			}
			// The acknowledgement of the reset; in balanced transmission the station's
			// own requests of the link may come first.
			acked := false
			for deadline := time.After(2 * time.Second); !acked; {
				select {
				case f, ok := <-frames:
					if !ok {
						t.Fatal("the line ended before the reset was acknowledged")
					}
					c := link.Control(f.Control)
					acked = f.Kind == ft12.KindSingle || (f.Kind == ft12.KindFixed && !c.PRM() && c.Func() == link.FuncAck)
				case <-deadline:
					t.Fatal("no acknowledgement of the waiting reset within 2 s")
				}
			}
			// The station still serves: the line has not ended.
			select {
			case err := <-done:
				t.Fatalf("the station stopped: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			cancel()
			_ = a.Close()
			select {
			case err := <-done:
				t.Logf("the station stopped: %v", err) // after cancel; its error is not under test
			case <-time.After(2 * time.Second):
				t.Fatal("the station did not stop within 2 s")
			}
		})
	}
}

// An event sent while the line's transport has failed, before ServeLine has seen it, is
// kept for the next line as between lines: the server refuses it with iec101.ErrClosed
// (go-iec60870-5 v0.16.0). Class 2 data is not kept.
func TestSendOnAFailedLineKeepsTheEvent(t *testing.T) {
	leakCheck(t)
	m, err := Parse([]byte(testModel))
	if err != nil {
		t.Fatal(err)
	}
	st, err := New(m, Options{Link: linkOf(t, "unbalanced"), RetryInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	srv, err := server.New(b, server.Config{Params: st.opts.Link.Params, LinkAddr: st.opts.Link.Addr, CommonAddr: 1})
	if err != nil {
		t.Fatal(err)
	}
	_ = a.Close()
	select {
	case <-srv.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the server did not see the failed transport")
	}
	defer func() { _ = srv.Close() }()
	st.mu.Lock()
	st.cur = srv
	st.mu.Unlock()

	event := asdu.New(asdu.CauseSpontaneous, 1, asdu.SinglePoint{IOA: 1, Value: true})
	st.send(event, server.Class1)
	st.send(asdu.New(asdu.CausePeriodic, 1, asdu.MeasuredFloat{IOA: 2, Value: 1}), server.Class2)
	st.mu.Lock()
	backlog := st.backlog
	st.cur = nil
	st.mu.Unlock()
	if len(backlog) != 1 || backlog[0] != event {
		t.Fatalf("backlog %v, want the event only", backlog)
	}

	// The next line takes it.
	a2, b2 := net.Pipe()
	defer func() { _ = a2.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- st.ServeLine(ctx, b2, "next") }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		st.mu.Lock()
		cur, left := st.cur, len(st.backlog)
		st.mu.Unlock()
		if cur != nil && left == 0 && cur.Pending(server.Class1) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the next line did not take the event: %d kept", left)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	stopErr := <-done
	t.Logf("the station stopped: %v", stopErr) // after cancel; its error is not under test
}
