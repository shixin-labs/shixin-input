package client

import (
	"testing"
	"time"

	"shixin/internal/ipc"
	"shixin/internal/policy"
)

// A direct commit slower than the budget: the key stays eaten (the engine
// has it), and its commit is inserted once, later, never also by the app.
func TestDirectCommitTimeoutStaysEaten(t *testing.T) {
	f := startFake(t)
	f.delay = 50 * time.Millisecond
	h := newHarness(t, f.path, nil)
	h.c.opt.Budget = time.Millisecond
	if !h.c.HandleKey(',', 0) {
		t.Fatal("',' passed to the app after a timeout: the engine commits it too")
	}
	if got := h.rec.commits(); got != "" {
		t.Fatalf("commit before the result arrived: %q", got)
	}
	// Marked text when the key returns keeps the app from typing it too.
	if h.rec.preedit != "," || h.c.Stats().Timeouts != 1 {
		t.Fatalf("marked %q, stats %+v", h.rec.preedit, h.c.Stats())
	}
	h.settle()
	if got := h.rec.commits(); got != "，" || h.rec.preedit != "" || len(h.c.marked) != 0 {
		t.Fatalf("commits %q, marked %q (%q): want one \"，\" replacing the mark", got, h.rec.preedit, h.c.marked)
	}
}

// All of one key's waits share one budget: a late focus reply followed by
// a slow direct commit must not wait twice.
func TestKeyWaitsShareOneBudget(t *testing.T) {
	const budget = 100 * time.Millisecond
	c := New(Options{PerAppContexts: true, Budget: budget}, &recorder{})
	defer c.timer.Stop()
	cn := &conn{out: make(chan outMsg, 16)}
	c.conn.Store(cn)
	idle, composing := fakePolicies()
	c.pols.Store(&map[uint16]*policy.Policy{1: idle, 2: composing})
	c.FocusIn("first", false)
	go func() { // answers focus late and never answers the key
		for m := range cn.out {
			if m.typ == ipc.TypeKey {
				return
			}
			if m.typ == ipc.TypeClear && m.key.Seq == c.sent.Load() {
				time.Sleep(budget * 7 / 10)
			}
			c.push(evResult, &ipc.Result{Ctx: m.key.Ctx, Seq: m.key.Seq, Policy: 1})
			if m.key.Seq != 0 {
				c.arrived.Store(m.key.Seq)
			}
			c.signalArrived()
		}
	}()
	t0 := time.Now()
	if !c.HandleKey(',', 0) {
		t.Fatal("',' passed after the focus reply arrived")
	}
	if d := time.Since(t0); d > budget*3/2 {
		t.Fatalf("one key waited %v with a %v budget", d, budget)
	}
}

// hookRecorder runs hook once, from the first status change.
type hookRecorder struct {
	recorder
	hook func()
}

func (r *hookRecorder) Status(s Status) {
	r.recorder.Status(s)
	if h := r.hook; h != nil {
		r.hook = nil
		h()
	}
}

// Replies published while the key handler runs (after its first drain)
// must be applied before the key is classified: the reader marks a result
// arrived only after queueing it. The status callback stands in for the
// reader, publishing the focus replies at the end of that drain.
func TestFocusRepliesDuringKeyAreApplied(t *testing.T) {
	a := &hookRecorder{}
	c := New(Options{PerAppContexts: true, Budget: time.Second}, a)
	defer c.timer.Stop()
	cn := &conn{out: make(chan outMsg, 16)}
	c.conn.Store(cn)
	idle, composing := fakePolicies()
	c.pols.Store(&map[uint16]*policy.Policy{1: idle, 2: composing})
	c.FocusIn("app", false)
	c.push(evResult, &ipc.Result{Ctx: 99}) // gives the drain work to finish
	c.status = Status{Connected: true}     // ... and a status change to report
	a.hook = func() {
		for len(cn.out) > 0 {
			m := <-cn.out
			c.push(evResult, &ipc.Result{Ctx: m.key.Ctx, Seq: m.key.Seq, Policy: 1})
			if m.key.Seq != 0 {
				c.arrived.Store(m.key.Seq)
			}
		}
	}
	if !c.HandleKey('n', 0) {
		t.Fatal("first key passed with the focus replies already arrived")
	}
	if a.hook != nil {
		t.Fatal("the reader stand-in never ran")
	}
}

// The ordering barrier has the same gap: a commit published after the
// key's first drain must reach the app before the key the app handles.
func TestBarrierAppliesResultsArrivedDuringKey(t *testing.T) {
	a := &hookRecorder{}
	c := New(Options{Budget: time.Second}, a)
	defer c.timer.Stop()
	c.conn.Store(&conn{out: make(chan outMsg, 16)})
	idle, composing := fakePolicies()
	c.pols.Store(&map[uint16]*policy.Policy{1: idle, 2: composing})
	c.cur, c.spec = idle, idle
	c.seq = 1 // an eaten "," whose commit is on its way
	c.keys[1] = sentKey{seq: 1, keysym: ',', eaten: true}
	c.push(evResult, &ipc.Result{Ctx: 99})
	c.status = Status{Connected: true}
	a.hook = func() {
		c.push(evResult, &ipc.Result{Ctx: 1, Seq: 1, Policy: 1, Flags: ipc.ResultHandled, Commit: []byte("，")})
		c.arrived.Store(1)
	}
	if c.HandleKey('v', policy.SuperMask) {
		t.Fatal("Cmd-V eaten")
	}
	if got := a.commits(); got != "，" {
		t.Fatalf("when Cmd-V reached the app, commits were %q", got)
	}
}

func TestDisconnectClearsOrphanedPendingSeq(t *testing.T) {
	a := &recorder{}
	c := New(Options{Budget: 50 * time.Millisecond}, a)
	defer c.timer.Stop()
	cn := &conn{out: make(chan outMsg, 16)}
	c.conn.Store(cn)
	idle, composing := fakePolicies()
	c.pols.Store(&map[uint16]*policy.Policy{1: idle, 2: composing})
	c.cur, c.spec = idle, idle

	// Simulate sendSeq posting to cn while serve() concurrently ran
	// arrived.Store(sent.Load()) before sendSeq stored c.seq.
	if !c.sendKey('n', 0, 0, true) {
		t.Fatal("sendKey failed")
	}
	c.conn.Store(nil)
	c.pushConn(evDisconnected, cn)
	// c.arrived is still 0 (pre-increment), while c.seq is 1.
	if !c.pending() {
		t.Fatal("expected pending before Drain")
	}
	t0 := time.Now()
	if c.HandleKey('a', 0) {
		t.Fatal("key should pass while disconnected")
	}
	if d := time.Since(t0); d >= 25*time.Millisecond {
		t.Fatalf("disconnected key stalled for %v (orphaned pending seq)", d)
	}
	if c.pending() {
		t.Fatal("pending should be cleared after draining evDisconnected")
	}
}

func TestOwnedFirstIgnoresModifierRelease(t *testing.T) {
	a := &recorder{}
	c := New(Options{Budget: time.Millisecond}, a)
	defer c.timer.Stop()
	cn := &conn{out: make(chan outMsg, 16)}
	c.conn.Store(cn)
	idle, composing := fakePolicies()
	c.pols.Store(&map[uint16]*policy.Policy{1: idle, 2: composing})
	c.cur, c.spec = idle, nil
	// A prior pending request makes state unknown so Shift+1 is retained.
	c.seq = 1
	c.shiftDown = true
	if !c.HandleKey('!', policy.ShiftMask) {
		t.Fatal("shifted key should be retained while state is unknown")
	}
	if c.ownedFirst == 0 {
		t.Fatal("expected ownedFirst to be set")
	}
	// Releasing Shift before the engine replies must not commit the retained
	// character or tear down the retained composition.
	if c.HandleKey(policy.KeyShiftL, policy.ReleaseMask) {
		t.Fatal("Shift release should pass through")
	}
	if c.ownedFirst == 0 {
		t.Fatal("Shift release cleared ownedFirst")
	}
	if got := a.commits(); got != "" {
		t.Fatalf("Shift release prematurely committed %q", got)
	}
	if c.shiftDown {
		t.Fatal("shiftDown was not cleared on Shift release")
	}
}

type candHookRecorder struct {
	recorder
	hook func()
}

func (r *candHookRecorder) Candidates(res *ipc.Result) {
	r.recorder.Candidates(res)
	if h := r.hook; h != nil {
		r.hook = nil
		h()
	}
}

// Regression: when a FocusIn's trailing Clear reply arrives on the reader
// goroutine while drainOnce() is still processing an earlier batch (such as
// the prior context's reply or an intermediate FocusIn/Clear), c.arrived
// reaches c.seq before the new slot is drained. drainOnce() must not promote
// the stale Passthrough c.cur into c.spec; Drain() must continue and apply the
// newly arrived focus policy so the first letter after an app switch is eaten.
func TestPartialDrainDoesNotPoisonSpecWithPassthrough(t *testing.T) {
	a := &candHookRecorder{}
	c := New(Options{PerAppContexts: true, Budget: time.Second}, a)
	defer c.timer.Stop()
	cn := &conn{out: make(chan outMsg, 32)}
	c.conn.Store(cn)
	idle, composing := fakePolicies()
	c.pols.Store(&map[uint16]*policy.Policy{1: idle, 2: composing})

	// Establish app 1, then switch to app 2.
	c.FocusIn("first", false)
	for len(cn.out) > 0 {
		<-cn.out
	}
	c.cur, c.spec = idle, idle
	c.arrived.Store(c.seq)

	c.FocusOut()
	c.FocusIn("second", false)
	var fenceSeq, trailingSeq uint32
	for len(cn.out) > 0 {
		m := <-cn.out
		if m.key.Ctx == c.ctx && m.typ == ipc.TypeClear {
			if fenceSeq == 0 {
				fenceSeq = m.key.Seq
			} else {
				trailingSeq = m.key.Seq
			}
		}
	}
	if fenceSeq == 0 || trailingSeq == 0 {
		t.Fatalf("missing focus clears: fence=%d trailing=%d", fenceSeq, trailingSeq)
	}

	// Queue the fence Clear + FocusIn(seq=0) without Policy (or an accepted
	// empty result) so drainOnce runs Candidates while trailingSeq is still
	// pending; inside Candidates, simulate the reader pushing trailingSeq and
	// advancing c.arrived to c.seq before drainOnce reaches c.head.Store(t).
	c.push(evResult, &ipc.Result{Ctx: c.ctx, Seq: fenceSeq, Policy: 1})
	c.arrived.Store(fenceSeq)
	c.push(evResult, &ipc.Result{Ctx: c.ctx, Seq: 0}) // Policy 0 (not installed -> c.cur stays Passthrough)
	a.hook = func() {
		c.push(evResult, &ipc.Result{Ctx: c.ctx, Seq: trailingSeq, Policy: 1})
		c.arrived.Store(trailingSeq)
	}

	if !c.HandleKey('n', 0) {
		t.Fatal("first letter after app switch escaped to app because partial Drain poisoned c.spec with Passthrough")
	}
	if a.hook != nil {
		t.Fatal("reader hook never ran during drainOnce")
	}
	if a.preedit != "n" {
		t.Fatalf("marked %q, want %q", a.preedit, "n")
	}
}

// Concurrent stress test: rapid app switches interleaved with first-letter key
// presses against a live reply goroutine must never let the first letter leak.
func TestRapidAppSwitchFirstKeyCaptured(t *testing.T) {
	a := &recorder{}
	c := New(Options{PerAppContexts: true, Budget: 20 * time.Millisecond}, a)
	defer c.timer.Stop()
	cn := &conn{out: make(chan outMsg, 256)}
	c.conn.Store(cn)
	idle, composing := fakePolicies()
	c.pols.Store(&map[uint16]*policy.Policy{1: idle, 2: composing})

	done := make(chan struct{})
	go func() {
		defer close(done)
		for m := range cn.out {
			if m.typ == ipc.TypeFocusOut {
				continue
			}
			r := ipc.Result{Ctx: m.key.Ctx, Seq: m.key.Seq, Policy: 1}
			if m.typ == ipc.TypeKey {
				r.Policy = 2
				r.Flags = ipc.ResultHandled | ipc.ResultComposing
				r.Preedit = []byte{byte(m.key.Keysym)}
			}
			c.push(evResult, &r)
			if r.Seq != 0 {
				c.arrived.Store(r.Seq)
			}
			c.signalArrived()
		}
	}()

	apps := []string{"com.google.Chrome", "com.tinyspeck.slackmacgap", "com.apple.Notes"}
	for i := range 200 {
		c.FocusOut()
		c.FocusIn(apps[i%len(apps)], false)
		if !c.HandleKey('n', 0) {
			t.Fatalf("iteration %d: first letter after switching to %s escaped to app", i, apps[i%len(apps)])
		}
		if a.preedit != "n" {
			t.Fatalf("iteration %d: marked %q, want %q", i, a.preedit, "n")
		}
	}
	close(cn.out)
	<-done
}
