// SPDX-License-Identifier: MIT

package station

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/otfabric/go-iec60870-5/ft12"
	"github.com/otfabric/go-iec60870-5/link"
)

// A reset that already waits on the line when the device comes up is answered, and the
// device goes on serving. The server of go-iec60870-5 v0.19.0 would read the reset before
// New has stored its link station; line.Gate holds the read back until New has returned.
// Under -race the test fails without the gate.
func TestFrameWaitingWhenTheLineComesUp(t *testing.T) {
	defer leakCheck(t)()
	st, err := New(Demo(), Options{LinkAddr: -1, CommonAddr: -1})
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	defer func() { _ = a.Close() }()
	raw, err := ft12.Frame{Kind: ft12.KindFixed, Control: primary(link.FuncResetLink, false, false), Addr: uint16(st.la)}.Encode(ftp)
	if err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() {
		_ = a.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, err := a.Write(raw)
		written <- err
	}()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- st.Serve(ctx, b, "early") }()
	if err := <-written; err != nil {
		t.Fatalf("the waiting reset was not read: %v", err)
	}
	_ = a.SetReadDeadline(time.Now().Add(2 * time.Second))
	f, err := ft12.NewDecoder(a, ftp).Next()
	if err != nil {
		t.Fatalf("no answer to the waiting reset: %v", err)
	}
	if c := link.Control(f.Control); f.Kind != ft12.KindSingle && (c.PRM() || c.Func() != link.FuncAck) {
		t.Errorf("answer %+v, want an acknowledgement", f)
	}
	// The device still serves: the line has not ended.
	select {
	case err := <-done:
		t.Fatalf("the device stopped: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	_ = a.Close()
	select {
	case err := <-done:
		t.Logf("the device stopped: %v", err) // after cancel; its error is not under test
	case <-time.After(2 * time.Second):
		t.Fatal("the device did not stop within 2 s")
	}
}
