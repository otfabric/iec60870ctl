// SPDX-License-Identifier: MIT

package line

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

// A Read waits for Open; writes go through at once; Close lets a waiting Read through and
// closes the line when it is an io.Closer.
func TestGate(t *testing.T) {
	t.Run("read waits for open", func(t *testing.T) {
		a, b := net.Pipe()
		defer func() { _ = a.Close() }()
		g := NewGate(b)
		go func() { _, _ = a.Write([]byte{0x10}) }()
		got := make(chan byte, 1)
		go func() {
			buf := make([]byte, 1)
			if n, err := g.Read(buf); n == 1 && err == nil {
				got <- buf[0]
			}
			close(got)
		}()
		select {
		case <-got:
			t.Fatal("Read returned before Open")
		case <-time.After(50 * time.Millisecond):
		}
		g.Open()
		g.Open() // more than once
		if b, ok := <-got; !ok || b != 0x10 {
			t.Fatalf("Read after Open: %#x, %v", b, ok)
		}
		if err := g.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Write([]byte{1}); err == nil {
			t.Error("the line is open after Close")
		}
	})
	t.Run("write and close without a closer", func(t *testing.T) {
		var buf bytes.Buffer
		g := NewGate(&buf)
		if n, err := g.Write([]byte("ab")); n != 2 || err != nil || buf.String() != "ab" {
			t.Fatalf("Write: %d, %v, %q", n, err, buf.String())
		}
		if err := g.Close(); err != nil {
			t.Fatal(err)
		}
		// Close opened the gate: Read does not wait.
		if n, err := g.Read(make([]byte, 4)); n != 2 || err != nil {
			t.Fatalf("Read after Close: %d, %v", n, err)
		}
		if _, err := g.Read(make([]byte, 4)); err != io.EOF {
			t.Fatalf("Read at the end: %v", err)
		}
	})
}
