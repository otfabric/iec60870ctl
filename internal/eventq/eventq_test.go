// SPDX-License-Identifier: MIT

package eventq

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// log records the events it is given once open is closed.
type log struct {
	open chan struct{}
	mu   sync.Mutex
	l    []string
}

func (g *log) write(e string) {
	<-g.open
	g.mu.Lock()
	defer g.mu.Unlock()
	g.l = append(g.l, e)
}

func (g *log) events() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.l)
}

func gap(n int64, next *string) string {
	if next == nil {
		return fmt.Sprintf("dropped %d at the end", n)
	}
	return fmt.Sprintf("dropped %d before %s", n, *next)
}

func setQueue(t *testing.T, size int, drain time.Duration) {
	t.Helper()
	oldSize, oldDrain := Size, DrainTimeout
	Size, DrainTimeout = size, drain
	t.Cleanup(func() { Size, DrainTimeout = oldSize, oldDrain })
}

// waitTaken waits until the writer has taken every queued event.
func waitTaken[E any](t *testing.T, q *Queue[E]) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(q.events) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the writer does not take the queued events")
		}
		time.Sleep(time.Millisecond)
	}
}

// Events that find the queue full are dropped and counted: the count is
// written before the next event, and at the end for those dropped last.
func TestQueueDropsAndCounts(t *testing.T) {
	setQueue(t, 1, 5*time.Second)
	g := &log{open: make(chan struct{})}
	q := New(g.write, gap)
	q.Add("first") // taken by the writer, which waits on the log
	waitTaken(t, q)
	q.Add("a")
	start := time.Now()
	q.Add("lost-1")
	q.Add("lost-2")
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Add waited %s", d)
	}
	close(g.open)
	waitTaken(t, q)
	q.Add("b")
	waitTaken(t, q)
	q.Add("c")
	q.Add("lost-3") // the queue holds c, or the writer is on it: either way counted
	n := q.Close()
	got := g.events()
	want := []string{"first", "a", "dropped 2 before b", "b", "c"}
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("events %q, want %q first", got, want)
	}
	switch rest := got[len(want):]; {
	case len(rest) == 1 && rest[0] == "dropped 1 at the end" && n == 3:
	case len(rest) == 1 && rest[0] == "lost-3" && n == 2:
	default:
		t.Errorf("then %q with %d not written", rest, n)
	}
}

// Close waits at most DrainTimeout for a log that takes nothing, counts the
// events not written, and nothing is written after it gave up.
func TestQueueCloseIsBounded(t *testing.T) {
	setQueue(t, 8, 50*time.Millisecond)
	g := &log{open: make(chan struct{})}
	q := New(g.write, gap)
	for i := range 3 {
		q.Add(fmt.Sprint(i))
	}
	start := time.Now()
	n := q.Close()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Close waited %s", d)
	}
	if n != 3 {
		t.Errorf("Close: %d not written, want 3", n)
	}
	close(g.open)
	select {
	case <-q.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the abandoned writer did not end")
	}
	if got := g.events(); len(got) > 1 {
		t.Errorf("written after Close gave up: %q", got)
	}
}
