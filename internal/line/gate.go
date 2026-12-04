// SPDX-License-Identifier: MIT

package line

import (
	"io"
	"sync"
)

// Gate is a line whose reads wait until [Gate.Open].
//
// A serial server of go-iec60870-5 v0.19.0 (iec101/server, iec103/server) starts the reader
// of its link station in New before it stores that station, and the reader takes a frame
// that already waits on the line at once. Its answer (End of Initialization after a reset
// of the link) then reads the station New has not stored yet: a data race, after which the
// server can stop. A station hands New a Gate and opens it when New has returned, so that
// the first frame is read only after the server is complete. Drop the Gate once
// go-iec60870-5 orders this itself.
type Gate struct {
	rw   io.ReadWriter
	once sync.Once
	open chan struct{}
}

// NewGate returns a closed gate over rw: Read waits until Open or Close.
func NewGate(rw io.ReadWriter) *Gate {
	return &Gate{rw: rw, open: make(chan struct{})}
}

// Open lets Read through. It may be called more than once.
func (g *Gate) Open() { g.once.Do(func() { close(g.open) }) }

// Read reads from the line once the gate is open.
func (g *Gate) Read(b []byte) (int, error) {
	<-g.open
	return g.rw.Read(b)
}

// Write writes to the line; writes are not held back.
func (g *Gate) Write(b []byte) (int, error) { return g.rw.Write(b) }

// Close opens the gate, so that no Read stays waiting, and closes the line when it can be
// closed.
func (g *Gate) Close() error {
	g.Open()
	if c, ok := g.rw.(io.Closer); ok {
		return c.Close()
	}
	return nil
}
