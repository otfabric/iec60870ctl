// SPDX-License-Identifier: MIT

// Package eventq writes the event log of a simulated station on a goroutine of its own.
//
// The events of `server start` are logged on the station's protocol goroutines: the
// accept loop of a TCP line, the line being served, the simulations. None of them may
// wait for the output: a stdout that does not take it (a pipe whose reader stopped, a
// paused terminal) would stop the station. A Queue takes the events without blocking and
// one goroutine writes them; an event that finds the queue full is dropped and counted,
// and the writer reports the count before the next event it writes.
package eventq

import (
	"sync/atomic"
	"time"
)

// Size is the number of events that wait for the output; DrainTimeout bounds the wait
// for them when the station stops. Variables for the tests.
var (
	Size         = 1024
	DrainTimeout = 2 * time.Second
)

// Queue is the event log of a station.
type Queue[E any] struct {
	log    func(E)
	gap    func(n int64, next *E) E // the event that reports n dropped events, before next (nil at the end)
	events chan item[E]
	stop   chan struct{} // closed by Close: write what is queued, then end
	done   chan struct{} // closed when the writer has ended

	pending   atomic.Int64 // dropped since the last event queued
	dropped   atomic.Int64 // dropped in all
	queued    atomic.Int64
	written   atomic.Int64
	abandoned atomic.Bool // Close gave up waiting: write nothing more
}

type item[E any] struct {
	e       E
	dropped int64
}

// New starts the writer of log. gap builds the event that reports n dropped events; next
// is the event written after it, or nil when the queue closes.
func New[E any](log func(E), gap func(n int64, next *E) E) *Queue[E] {
	q := &Queue[E]{log: log, gap: gap, events: make(chan item[E], Size), stop: make(chan struct{}), done: make(chan struct{})}
	go q.run()
	return q
}

// Add queues e without blocking. Several goroutines may call it at once.
func (q *Queue[E]) Add(e E) {
	n := q.pending.Swap(0)
	select {
	case q.events <- item[E]{e: e, dropped: n}:
		q.queued.Add(1)
	default:
		q.pending.Add(n + 1)
		q.dropped.Add(1)
	}
}

func (q *Queue[E]) run() {
	defer close(q.done)
	for {
		var it item[E]
		select {
		case it = <-q.events:
		case <-q.stop:
			select {
			case it = <-q.events:
			default:
				if n := q.pending.Swap(0); n > 0 && !q.abandoned.Load() {
					q.log(q.gap(n, nil))
				}
				return
			}
		}
		if q.abandoned.Load() {
			return
		}
		if it.dropped > 0 {
			q.log(q.gap(it.dropped, &it.e))
		}
		q.log(it.e)
		q.written.Add(1)
	}
}

// Close writes the queued events, waiting at most DrainTimeout, and returns the number of
// events not written: dropped, or still queued when the wait ended. Call it once no more
// events are added.
func (q *Queue[E]) Close() int64 {
	close(q.stop)
	t := time.NewTimer(DrainTimeout)
	defer t.Stop()
	select {
	case <-q.done:
	case <-t.C:
		q.abandoned.Store(true)
	}
	return q.dropped.Load() + q.queued.Load() - q.written.Load()
}
