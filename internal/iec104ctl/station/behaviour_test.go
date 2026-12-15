// SPDX-License-Identifier: MIT

package station_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-iec60870-5/asdu"
	iec104 "github.com/otfabric/go-iec60870-5/iec104"
	"github.com/otfabric/go-iec60870-5/iec104/client"
	"github.com/otfabric/iec60870ctl/internal/iec104ctl/stationtest"
)

// lively is a model whose values change by themselves, quickly.
const lively = `
station: {common_address: 7, cyclic_interval: 100ms}
points:
  - {ioa: 1, type: M_SP_NA_1, value: false, simulate: {mode: toggle, interval: 60ms}}
  - {ioa: 2, type: M_ME_NC_1, value: 0, simulate: {mode: ramp, interval: 60ms, min: 0, max: 100, step: 1}}
  - {ioa: 3, type: M_ME_NB_1, value: 5, time_tag: false}
  - {ioa: 4, type: M_DP_NA_1, value: off}
commands:
  - {ioa: 10, type: C_DC_NA_1, target: 4, select_required: true, select_timeout: 150ms}
  - {ioa: 11, type: C_SC_NA_1}
`

// recorder collects what a station sends.
type recorder struct {
	mu   sync.Mutex
	seen []*asdu.ASDU
}

func (r *recorder) HandleASDU(a *asdu.ASDU) {
	r.mu.Lock()
	r.seen = append(r.seen, a)
	r.mu.Unlock()
}

func (r *recorder) count(match func(*asdu.ASDU) bool) (n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.seen {
		if match(a) {
			n++
		}
	}
	return n
}

func dial(t *testing.T, st *stationtest.Station, opts ...client.Option) *client.Client {
	t.Helper()
	opts = append([]client.Option{client.WithParams(stationtest.Params()), client.WithRequestTimeout(3 * time.Second)}, opts...)
	c, err := client.Dial(context.Background(), st.Addr(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSimulationAndEvents(t *testing.T) {
	st := stationtest.Start(t, lively)

	// Changes of state that happen while nobody is connected are kept and delivered; the
	// measured values of that time are not.
	time.Sleep(300 * time.Millisecond)
	rec := &recorder{}
	c := dial(t, st, client.WithHandler(rec))
	isEvent := func(typ asdu.TypeID) func(*asdu.ASDU) bool {
		return func(a *asdu.ASDU) bool { return a.Type == typ && a.Cause == asdu.CauseSpontaneous }
	}
	eventually(t, "the queued state changes", func() bool { return rec.count(isEvent(asdu.M_SP_TB_1)) >= 3 })
	if n := rec.count(isEvent(asdu.M_ME_TF_1)); n > 2 {
		t.Errorf("%d measured values from before the connection were delivered: they are not queued", n)
	}
	// From now on both arrive as they change, with the time tag of the station.
	eventually(t, "spontaneous measured values", func() bool { return rec.count(isEvent(asdu.M_ME_TF_1)) >= 3 })
	eventually(t, "cyclic measured values", func() bool {
		return rec.count(func(a *asdu.ASDU) bool { return a.Cause == asdu.CausePeriodic && a.Type == asdu.M_ME_NB_1 }) >= 2
	})
	rec.mu.Lock()
	for _, a := range rec.seen {
		if a.CommonAddr != 7 {
			t.Errorf("an ASDU for station %d from station 7", a.CommonAddr)
		}
		if sp, ok := a.First().(asdu.SinglePoint); ok && a.Cause == asdu.CauseSpontaneous {
			if d := time.Since(sp.Time.Time); d < 0 || d > time.Minute {
				t.Errorf("time tag of an event is %s old", d)
			}
		}
	}
	rec.mu.Unlock()

	// A point without time tag is reported without one.
	st.Set(3, 6)
	eventually(t, "the untagged event", func() bool {
		return rec.count(func(a *asdu.ASDU) bool { return a.Type == asdu.M_ME_NB_1 && a.Cause == asdu.CauseSpontaneous }) == 1
	})

	// A clock synchronization moves the time tags.
	future := time.Now().Add(48 * time.Hour)
	if err := c.ClockSync(context.Background(), 7, future); err != nil {
		t.Fatal(err)
	}
	eventually(t, "an event with the new time", func() bool {
		return rec.count(func(a *asdu.ASDU) bool {
			sp, ok := a.First().(asdu.SinglePoint)
			return ok && a.Cause == asdu.CauseSpontaneous && sp.Time.After(time.Now().Add(47*time.Hour))
		}) > 0
	})
}

func negative(t *testing.T, err error, cause asdu.Cause) {
	t.Helper()
	var neg *iec104.NegativeError
	if !errors.As(err, &neg) || neg.Cause() != cause {
		t.Errorf("error %v, want a refusal with cause %s", err, cause)
	}
}

func TestSelectBeforeOperate(t *testing.T) {
	st := stationtest.Start(t, lively)
	ctx := context.Background()
	rec := &recorder{}
	a, b := dial(t, st, client.WithHandler(rec)), dial(t, st)
	off := asdu.DoubleCommand{IOA: 10, Value: asdu.DoubleOff}
	on := asdu.DoubleCommand{IOA: 10, Value: asdu.DoubleOn}
	sel := func(c asdu.DoubleCommand) asdu.DoubleCommand { c.Select = true; return c }
	state := func() any { v, _ := st.Value(4); return v }

	negative(t, a.Command(ctx, 7, on), asdu.CauseActivationCon) // execute without select
	negative(t, a.Deactivate(ctx, 7, sel(on)), asdu.CauseDeactivationCon)

	// Selected by one controlling station: the other can neither select nor execute.
	if err := a.Command(ctx, 7, sel(on)); err != nil {
		t.Fatal(err)
	}
	negative(t, b.Command(ctx, 7, sel(on)), asdu.CauseActivationCon)
	negative(t, b.Command(ctx, 7, on), asdu.CauseActivationCon)
	// That execute did not match the selection, which is gone with it.
	negative(t, a.Command(ctx, 7, on), asdu.CauseActivationCon)

	// An execute for another value than the selected one is refused.
	if err := a.Command(ctx, 7, sel(on)); err != nil {
		t.Fatal(err)
	}
	negative(t, a.Command(ctx, 7, off), asdu.CauseActivationCon)
	if state() != "off" {
		t.Fatalf("point 4 is %v after refused commands", state())
	}

	// Select, cancel: nothing to execute any more.
	if err := a.Command(ctx, 7, sel(on)); err != nil {
		t.Fatal(err)
	}
	if err := a.Deactivate(ctx, 7, sel(on)); err != nil {
		t.Fatal(err)
	}
	negative(t, a.Command(ctx, 7, on), asdu.CauseActivationCon)

	// A selection times out.
	if err := a.Command(ctx, 7, sel(on)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	negative(t, a.Command(ctx, 7, on), asdu.CauseActivationCon)

	// Select and execute: the point follows, and the change is reported as the return
	// information of a remote command, to the station that has data transfer started last.
	if err := b.Command(ctx, 7, sel(on)); err != nil {
		t.Fatal(err)
	}
	if err := b.Command(ctx, 7, on); err != nil {
		t.Fatal(err)
	}
	if state() != "on" {
		t.Errorf("point 4 is %v after select and execute", state())
	}
	// A selection ends with its connection.
	if err := b.Command(ctx, 7, sel(off)); err != nil {
		t.Fatal(err)
	}
	_ = b.Close()
	eventually(t, "the selection to end with its connection", func() bool {
		return a.Command(ctx, 7, sel(off)) == nil
	})

	// What the station does not have, or cannot do.
	negative(t, a.Command(ctx, 7, asdu.SingleCommand{IOA: 99, Value: true}), asdu.CauseUnknownIOA)
	negative(t, a.Command(ctx, 7, asdu.DoubleCommand{IOA: 10, Value: asdu.DoubleIndeterminate}), asdu.CauseActivationCon)
	negative(t, a.Command(ctx, 7, asdu.SingleCommand{IOA: 10, Value: true}), asdu.CauseActivationCon)
	_, err := a.CounterInterrogate(ctx, 7, 9, asdu.FreezeRead)
	negative(t, err, asdu.CauseActivationCon)
	negative(t, a.ResetProcess(ctx, 7, 9), asdu.CauseActivationCon)
	if _, err := a.Read(ctx, 7, 99); err == nil {
		t.Error("a read of an unknown address was answered")
	}
	if _, err := a.ListFiles(ctx, 7, 0); err == nil {
		t.Error("a station without files answered a directory call")
	}
	if err := a.PutFile(ctx, 7, 500, 1, []byte("x")); err == nil {
		t.Error("a station that takes no files took one")
	}
}

// groups is a model with points in interrogation group 1, counters only in group 2 (and
// counter group 1), and nothing in group 3 or counter groups 2 to 4.
const groups = `
station: {common_address: 1}
points:
  - {ioa: 1, type: M_SP_NA_1, value: true, group: 1}
  - {ioa: 2, type: M_ME_NB_1, value: 5, group: 1}
  - {ioa: 10, type: M_IT_NA_1, value: 100, group: 1}
  - {ioa: 11, type: M_IT_NA_1, value: 200, group: 2}
`

// answers returns what the recorder saw of the request of type typ that is selected by
// its qualifier: its confirmations and termination (matched on the qualifier) and the
// data sent with cause.
func answers(r *recorder, typ asdu.TypeID, qualifier func(asdu.InformationObject) bool, cause asdu.Cause) (con, negative, term, data int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.seen {
		switch {
		case a.Type == typ && len(a.Objects) == 1 && qualifier(a.Objects[0]):
			switch {
			case a.Cause == asdu.CauseActivationCon && a.Negative:
				negative++
			case a.Cause == asdu.CauseActivationCon:
				con++
			case a.Cause == asdu.CauseActivationTerm:
				term++
			}
		case a.Type != typ && a.Cause == cause:
			data += len(a.Objects)
		}
	}
	return con, negative, term, data
}

// through waits until the recorder has seen want terminations of the requests of type typ
// selected by qualifier. The client hands a link's ASDUs to the Handler in order on a
// goroutine of its own, so the Handler may lag behind a request that has returned; once a
// later request's termination is recorded, so is everything the station sent before it.
func through(t *testing.T, r *recorder, typ asdu.TypeID, qualifier func(asdu.InformationObject) bool, want int) {
	t.Helper()
	eventually(t, "the termination to reach the handler", func() bool {
		_, _, term, _ := answers(r, typ, qualifier, 0)
		return term >= want
	})
}

func stationRequest(o asdu.InformationObject) bool {
	i, ok := o.(asdu.Interrogation)
	return ok && i.Qualifier == asdu.QOIStation
}

func generalRead(o asdu.InformationObject) bool {
	ci, ok := o.(asdu.CounterInterrogation)
	return ok && ci.Request == asdu.CounterGeneral && ci.Freeze == asdu.FreezeRead
}

// refusedOnly fails unless the request was answered by one negative confirmation alone.
// It is called once a later request of the same connection is through: the station
// answers a connection's requests in order, so anything it sent for the refused request
// has been recorded by then.
func refusedOnly(t *testing.T, what string, con, negative, term, data int) {
	t.Helper()
	if con != 0 || negative != 1 || term != 0 || data != 0 {
		t.Errorf("%s: %d confirmations, %d negative, %d terminations, %d objects; want one negative confirmation alone", what, con, negative, term, data)
	}
}

func refusal(t *testing.T, st *stationtest.Station, kind, detail string) {
	t.Helper()
	for _, e := range st.Events() {
		if e.Event == kind && e.Detail == detail {
			return
		}
	}
	t.Errorf("no %s event %q in %+v", kind, detail, st.Events())
}

// An interrogation of a group with points is answered with them; one of a group without
// points, or with counters only, is refused with a negative confirmation alone; a station
// interrogation is answered even when the station has no points for it.
func TestInterrogationGroups(t *testing.T) {
	st := stationtest.Start(t, groups)
	rec := &recorder{}
	c := dial(t, st, client.WithHandler(rec))
	ctx := context.Background()
	data, err := c.Interrogate(ctx, 1, asdu.QOIGroup(1))
	if n := objects(data); err != nil || n != 2 {
		t.Fatalf("group 1: %d objects, %v", n, err)
	}
	for i, g := range []int{2, 3} {
		qoi := asdu.QOIGroup(g)
		_, err := c.Interrogate(ctx, 1, qoi)
		negative(t, err, asdu.CauseActivationCon)
		// A later request: once it is through, what the refused one drew is recorded.
		if _, err := c.Interrogate(ctx, 1, asdu.QOIStation); err != nil {
			t.Fatal(err)
		}
		through(t, rec, asdu.C_IC_NA_1, stationRequest, i+1)
		con, neg, term, n := answers(rec, asdu.C_IC_NA_1, func(o asdu.InformationObject) bool {
			i, ok := o.(asdu.Interrogation)
			return ok && i.Qualifier == qoi
		}, qoi.Cause())
		refusedOnly(t, fmt.Sprintf("group %d", g), con, neg, term, n)
		refusal(t, st, "interrogation", fmt.Sprintf("refused: group %d has no points", g))
	}

	// A station whose points are counters only answers a station interrogation, empty.
	only := stationtest.Start(t, `
station: {common_address: 1}
points:
  - {ioa: 10, type: M_IT_NA_1, value: 100}
`)
	rec = &recorder{}
	c = dial(t, only, client.WithHandler(rec))
	data, err = c.Interrogate(ctx, 1, asdu.QOIStation)
	if err != nil || objects(data) != 0 {
		t.Fatalf("station interrogation without points: %v %v", data, err)
	}
	through(t, rec, asdu.C_IC_NA_1, stationRequest, 1)
	con, neg, term, _ := answers(rec, asdu.C_IC_NA_1, stationRequest, asdu.QOIStation.Cause())
	if con != 1 || neg != 0 || term != 1 {
		t.Errorf("station interrogation without points: %d confirmations, %d negative, %d terminations", con, neg, term)
	}
}

func objects(data []*asdu.ASDU) (n int) {
	for _, a := range data {
		n += len(a.Objects)
	}
	return n
}

// totals reads every integrated total of the station: address, value and sequence number.
func totals(t *testing.T, c *client.Client) map[asdu.IOA]asdu.IntegratedTotal {
	t.Helper()
	data, err := c.CounterInterrogate(context.Background(), 1, asdu.CounterGeneral, asdu.FreezeRead)
	if err != nil {
		t.Fatal(err)
	}
	out := map[asdu.IOA]asdu.IntegratedTotal{}
	for _, a := range data {
		for _, o := range a.Objects {
			it := o.(asdu.IntegratedTotal)
			out[it.IOA] = asdu.IntegratedTotal{IOA: it.IOA, Value: it.Value, Sequence: it.Sequence}
		}
	}
	return out
}

// A counter interrogation of a counter group without integrated totals is refused with a
// negative confirmation alone, for every freeze; a refused freeze or reset leaves the
// counters as they were, sequence numbers included. A group with counters is answered.
func TestCounterGroupWithoutCountersIsRefused(t *testing.T) {
	st := stationtest.Start(t, groups)
	rec := &recorder{}
	c := dial(t, st, client.WithHandler(rec))
	ctx := context.Background()
	data, err := c.CounterInterrogate(ctx, 1, asdu.CounterGroup1, asdu.FreezeRead)
	if n := objects(data); err != nil || n != 1 {
		t.Fatalf("counter group 1: %d objects, %v", n, err)
	}
	before := totals(t, c)
	if len(before) != 2 {
		t.Fatalf("totals: %+v", before)
	}
	group := asdu.CounterGroup1 + 2
	for i, f := range []uint8{asdu.FreezeRead, asdu.FreezeWithoutReset, asdu.FreezeWithReset, asdu.FreezeResetOnly} {
		_, err := c.CounterInterrogate(ctx, 1, group, f)
		negative(t, err, asdu.CauseActivationCon)
		after := totals(t, c) // a later request
		through(t, rec, asdu.C_CI_NA_1, generalRead, i+2)
		if len(after) != len(before) {
			t.Errorf("freeze %d: totals %+v, were %+v", f, after, before)
		}
		for ioa, it := range before {
			if after[ioa] != it {
				t.Errorf("freeze %d: counter %d is %+v, was %+v", f, ioa, after[ioa], it)
			}
		}
		con, neg, term, n := answers(rec, asdu.C_CI_NA_1, func(o asdu.InformationObject) bool {
			ci, ok := o.(asdu.CounterInterrogation)
			return ok && ci.Request == group && ci.Freeze == f
		}, asdu.CounterInterrogation{Request: group}.Cause())
		refusedOnly(t, fmt.Sprintf("freeze %d", f), con, neg, term, n)
	}
	refusal(t, st, "counter-interrogation", "refused: group 3 has no counters")
}

// A counter freeze command (freeze 1-3) is confirmed only, with no totals and no
// termination (IEC 60870-5-101:2003 7.4.8, mode C); a following counter request reads the
// frozen totals: the sequence number advanced, the value kept or reset to zero, the
// counters of other groups untouched.
func TestCounterFreezeIsConfirmedOnly(t *testing.T) {
	st := stationtest.Start(t, groups)
	rec := &recorder{}
	c := dial(t, st, client.WithHandler(rec))
	ctx := context.Background()
	group := asdu.CounterGroup1
	prev := totals(t, c)
	for i, f := range []uint8{asdu.FreezeWithoutReset, asdu.FreezeWithReset, asdu.FreezeResetOnly} {
		data, err := c.CounterInterrogate(ctx, 1, group, f)
		if err != nil || len(data) != 0 {
			t.Fatalf("freeze %d: %v %v", f, data, err)
		}
		now := totals(t, c) // a later request
		through(t, rec, asdu.C_CI_NA_1, generalRead, i+2)
		con, neg, term, n := answers(rec, asdu.C_CI_NA_1, func(o asdu.InformationObject) bool {
			ci, ok := o.(asdu.CounterInterrogation)
			return ok && ci.Request == group && ci.Freeze == f
		}, asdu.CounterInterrogation{Request: group}.Cause())
		if con != 1 || neg != 0 || term != 0 || n != 0 {
			t.Errorf("freeze %d: %d confirmations, %d negative, %d terminations, %d objects; want one confirmation alone", f, con, neg, term, n)
		}
		want := prev[10]
		want.Sequence = (want.Sequence + 1) % 32
		if f != asdu.FreezeWithoutReset {
			want.Value = 0
		}
		if now[10] != want {
			t.Errorf("freeze %d: counter 10 is %+v, want %+v", f, now[10], want)
		}
		if now[11] != prev[11] {
			t.Errorf("freeze %d: counter 11 of group 2 is %+v, was %+v", f, now[11], prev[11])
		}
		if !hasDetail(st, "counter-interrogation", fmt.Sprintf("request %d, freeze %d, 1 counters", group, f)) {
			t.Errorf("freeze %d: not logged: %+v", f, st.Events())
		}
		prev = now
	}
}

func hasDetail(st *stationtest.Station, kind, detail string) bool {
	for _, e := range st.Events() {
		if e.Event == kind && e.Detail == detail {
			return true
		}
	}
	return false
}

func TestBroadcastRequestsAreAnsweredAsTheStation(t *testing.T) {
	st := stationtest.Start(t, stationtest.Model)
	c := dial(t, st)
	ctx := context.Background()
	data, err := c.Interrogate(ctx, asdu.Broadcast, asdu.QOIStation)
	if err != nil || len(data) == 0 {
		t.Fatalf("broadcast interrogation: %d ASDUs, %v", len(data), err)
	}
	for _, a := range data {
		if a.CommonAddr != 1 {
			t.Errorf("answer to a broadcast with common address %d, want the station's own", a.CommonAddr)
		}
	}
	if err := c.ClockSync(ctx, asdu.Broadcast, time.Now()); err != nil {
		t.Errorf("broadcast clock synchronization: %v", err)
	}
	if err := c.ResetProcess(ctx, asdu.Broadcast, asdu.ResetProcessGeneral); err != nil {
		t.Errorf("broadcast reset: %v", err)
	}
	if _, err := c.CounterInterrogate(ctx, asdu.Broadcast, asdu.CounterGeneral, asdu.FreezeWithoutReset); err != nil {
		t.Errorf("broadcast counter interrogation: %v", err)
	}
	if n := st.Sessions(); n != 1 {
		t.Errorf("%d sessions", n)
	}
	// The event log tells a connection from a STOPDT.
	if err := c.StopDT(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the stop to be logged", func() bool { return st.HasEvent("stopped") })
	var kinds []string
	for _, e := range st.Events() {
		if e.Event == "connected" || e.Event == "started" || e.Event == "stopped" {
			kinds = append(kinds, e.Event)
		}
	}
	if got := strings.Join(kinds, " "); got != "connected started stopped" {
		t.Errorf("session events: %s", got)
	}
}
