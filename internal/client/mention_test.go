package client

import (
	"strings"
	"testing"
	"time"

	"shixin/internal/ipc"
	"shixin/internal/policy"
)

func mentionPolicies(rerankAttached bool) (idle, composing, ascii *policy.Policy) {
	idle, composing = fakePolicies()
	idle.Notify = policy.NotifyShift
	idle.Printable['.'-0x20] = policy.Act(policy.Eat, policy.Same)
	idle.Printable['_'-0x20] = policy.Act(policy.Eat, policy.Same)
	idle.Printable[',' - 0x20] = policy.Act(policy.Eat, policy.Same)
	idle.Printable['@'-0x20] = policy.Act(policy.Pass, policy.Same)
	for c := byte('A'); c <= 'Z'; c++ {
		idle.Printable[c-0x20] = policy.Act(policy.Eat, policy.Composing)
	}
	for c := byte('0'); c <= '9'; c++ {
		idle.Printable[c-0x20] = policy.Act(policy.PassNotify, policy.Same)
	}
	if rerankAttached {
		idle.CommandDefault = policy.Act(policy.PassNotify, policy.Same)
		idle.Printable['@'-0x20] = policy.Act(policy.PassNotify, policy.Same)
	}
	composing.Printable['@'-0x20] = policy.Act(policy.Eat, policy.Unknown)
	ascii = &policy.Policy{ID: 3, Composing: 2, Notify: policy.NotifyShift}
	return idle, composing, ascii
}

func newUnitClient(rerankAttached bool) (*Client, *recorder, *conn) {
	rec := &recorder{}
	c := New(Options{Budget: 20 * time.Millisecond}, rec)
	cn := &conn{out: make(chan outMsg, 64)}
	c.conn.Store(cn)
	c.connected = true
	idle, comp, ascii := mentionPolicies(rerankAttached)
	c.pols.Store(&map[uint16]*policy.Policy{1: idle, 2: comp, 3: ascii})
	c.cur, c.spec = idle, idle
	return c, rec, cn
}

func ackAll(c *Client, cn *conn, pol uint16, flags uint16) []outMsg {
	var sent []outMsg
	for {
		select {
		case m := <-cn.out:
			sent = append(sent, m)
			if m.key.Seq != 0 {
				c.push(evResult, &ipc.Result{Ctx: m.key.Ctx, Seq: m.key.Seq, Policy: pol, Flags: flags})
				c.arrived.Store(m.key.Seq)
			}
		default:
			c.Drain()
			return sent
		}
	}
}

func TestAtPassThroughBasicAndExits(t *testing.T) {
	c, rec, cn := newUnitClient(false)
	defer c.timer.Stop()
	now := time.Now()
	c.sp.now = func() time.Time { return now }

	// Type '@' with Shift: passes '@' and enters temporary pass-through.
	if c.HandleKey(policy.KeyShiftL, policy.ShiftMask) {
		t.Fatal("Shift down eaten")
	}
	if c.HandleKey('@', policy.ShiftMask) {
		t.Fatal("idle '@' eaten")
	}
	if c.HandleKey(policy.KeyShiftL, policy.ReleaseMask) {
		t.Fatal("Shift up eaten")
	}
	ackAll(c, cn, 1, 0)

	// Mention/email characters pass directly without preedit or IPC.
	var msgs []outMsg
	for _, k := range []struct {
		sym  uint32
		mods uint32
	}{
		{'k', 0}, {'y', 0}, {'l', 0}, {'e', 0}, {'.', 0}, {'z', 0},
		{policy.KeyShiftL, policy.ShiftMask}, {'K', policy.ShiftMask}, {policy.KeyShiftL, policy.ReleaseMask},
		{policy.KeyShiftL, policy.ShiftMask}, {'_', policy.ShiftMask}, {policy.KeyShiftL, policy.ReleaseMask},
		{'-', 0}, {'+', 0}, {'@', policy.ShiftMask}, {'1', 0},
	} {
		if c.HandleKey(k.sym, k.mods) {
			t.Fatalf("mention key %#x (mods %#x) eaten; want passed to app", k.sym, k.mods)
		}
		if k.sym == policy.KeyShiftL && k.mods == policy.ReleaseMask {
			msgs = append(msgs, ackAll(c, cn, 1, 0)...)
		}
	}
	if len(rec.log) != 0 || rec.preedit != "" {
		t.Fatalf("mention pass-through touched app text: %v", rec.log)
	}
	// Shift+K and Shift+_ notified the engine (with ReleaseMask) so Shift
	// release did not look like a bare Shift tap.
	msgs = append(msgs, ackAll(c, cn, 1, 0)...)
	var sawK, sawUnderscore bool
	for _, m := range msgs {
		if m.typ == ipc.TypeKey && m.key.Flags == ipc.KeyNotify && m.key.Mods&policy.ReleaseMask != 0 {
			if m.key.Keysym == 'K' {
				sawK = true
			}
			if m.key.Keysym == '_' {
				sawUnderscore = true
			}
		}
	}
	if !sawK || !sawUnderscore {
		t.Fatalf("missing held-Shift notify during @ pass-through: K=%v _=%v", sawK, sawUnderscore)
	}

	// Enter passes through and exits @ pass-through; next letter composes.
	if c.HandleKey(policy.KeyReturn, 0) {
		t.Fatal("Enter eaten")
	}
	if !c.HandleKey('n', 0) {
		t.Fatal("letter after Enter not eaten for Chinese composition")
	}
	c.CommitComposition()
	ackAll(c, cn, 1, 0)

	// Backspace deletes typed mention chars while staying in pass-through,
	// and deleting '@' itself exits pass-through.
	if c.HandleKey('@', policy.ShiftMask) || c.HandleKey('a', 0) || c.HandleKey(policy.KeyBackSpace, 0) {
		t.Fatal("@, a or first Backspace eaten")
	}
	if c.HandleKey('b', 0) {
		t.Fatal("letter after deleting 'a' (still after '@') eaten")
	}
	if c.HandleKey(policy.KeyBackSpace, 0) || c.HandleKey(policy.KeyBackSpace, 0) {
		t.Fatal("Backspace eaten")
	}
	if !c.HandleKey('n', 0) {
		t.Fatal("letter after deleting '@' not eaten")
	}
	c.CommitComposition()
	ackAll(c, cn, 1, 0)

	// Space, Tab, Escape, arrows, mouse click (ResetSpacing), FocusIn,
	// shortcuts and idle timeout all exit @ pass-through.
	exits := []struct {
		name string
		do   func()
	}{
		{"space", func() {
			if c.HandleKey(' ', 0) {
				t.Fatal("space eaten")
			}
		}},
		{"tab", func() {
			if c.HandleKey(policy.KeyTab, 0) {
				t.Fatal("tab eaten")
			}
		}},
		{"escape", func() {
			if c.HandleKey(policy.KeyEscape, 0) {
				t.Fatal("escape eaten")
			}
		}},
		{"down", func() {
			if c.HandleKey(policy.KeyDown, 0) {
				t.Fatal("down eaten")
			}
		}},
		{"mouse_reset", func() { c.ResetSpacing() }},
		{"shortcut", func() {
			if c.HandleKey('a', policy.SuperMask) {
				t.Fatal("Cmd+A eaten")
			}
		}},
		{"idle_timeout", func() { now = now.Add(spaceIdle + time.Second) }},
		{"focus_in", func() {
			c.FocusIn("com.google.Chrome", false)
			ackAll(c, cn, 1, 0)
		}},
	}
	for _, ex := range exits {
		if c.HandleKey('@', policy.ShiftMask) || c.HandleKey('x', 0) {
			t.Fatalf("%s: @x eaten", ex.name)
		}
		ex.do()
		if !c.HandleKey('n', 0) {
			t.Fatalf("%s: letter after exit not eaten", ex.name)
		}
		c.CommitComposition()
		ackAll(c, cn, 1, 0)
	}

	// Non-mention punctuation exits @ pass-through and is eaten by Chinese mode.
	if c.HandleKey('@', policy.ShiftMask) || c.HandleKey('k', 0) {
		t.Fatal("@k eaten")
	}
	go func() {
		m := <-cn.out
		c.push(evResult, &ipc.Result{Ctx: m.key.Ctx, Seq: m.key.Seq, Policy: 1, Flags: ipc.ResultHandled, Commit: []byte("，")})
		c.arrived.Store(m.key.Seq)
		c.signalArrived()
	}()
	if !c.HandleKey(',', 0) {
		t.Fatal("comma after @k not eaten for Chinese punctuation")
	}
	if !c.HandleKey('n', 0) {
		t.Fatal("letter after comma not eaten")
	}
}

func TestAtPassThroughRerankNotifies(t *testing.T) {
	c, rec, cn := newUnitClient(true)
	defer c.timer.Stop()
	if c.HandleKey('@', policy.ShiftMask) {
		t.Fatal("idle '@' eaten")
	}
	ackAll(c, cn, 1, 0)
	if c.HandleKey('k', 0) {
		t.Fatal("'k' after '@' eaten with rerank attached")
	}
	msgs := ackAll(c, cn, 1, 0)
	if len(msgs) != 1 || msgs[0].typ != ipc.TypeKey || msgs[0].key.Keysym != 'k' ||
		msgs[0].key.Flags != ipc.KeyNotify || msgs[0].key.Mods&policy.ReleaseMask == 0 {
		t.Fatalf("rerank notify = %+v, want KeyNotify ReleaseMask for 'k'", msgs)
	}
	if len(rec.log) != 0 {
		t.Fatalf("unexpected app output: %v", rec.log)
	}
}

func TestAtPassThroughShiftTimeoutDoesNotMark(t *testing.T) {
	c, rec, cn := newUnitClient(false)
	defer c.timer.Stop()
	c.opt.Budget = time.Millisecond

	if c.HandleKey(policy.KeyShiftL, policy.ShiftMask) || c.HandleKey('@', policy.ShiftMask) {
		t.Fatal("Shift/@ eaten")
	}
	ackAll(c, cn, 1, 0)
	// Shift release leaves spec nil; withhold its reply so the next letter times out.
	if c.HandleKey(policy.KeyShiftL, policy.ReleaseMask) {
		t.Fatal("Shift up eaten")
	}
	if c.HandleKey('k', 0) {
		t.Fatal("'k' after '@' was retained/marked on Shift-release timeout")
	}
	if rec.preedit != "" || c.ownedFirst != 0 {
		t.Fatalf("preedit %q, ownedFirst %d; want no marked text", rec.preedit, c.ownedFirst)
	}
	ackAll(c, cn, 1, 0)
}

func TestAtPassThroughNotTriggeredInEnglish(t *testing.T) {
	c, _, cn := newUnitClient(false)
	defer c.timer.Stop()
	c.ascii = true
	c.cur = c.policy(3)
	c.spec = c.cur
	if c.HandleKey('@', policy.ShiftMask) {
		t.Fatal("English '@' eaten")
	}
	if c.atPass {
		t.Fatal("English '@' activated Chinese @ pass-through")
	}
	// Switching back to Chinese must compose immediately.
	c.ascii = false
	c.cur = c.policy(1)
	c.spec = c.cur
	if !c.HandleKey('n', 0) {
		t.Fatal("letter after switching from English not eaten")
	}
	c.CommitComposition()
	ackAll(c, cn, 1, 0)
}

func TestAtPassThroughDoesNotAllocate(t *testing.T) {
	c, _, _ := newUnitClient(false)
	defer c.timer.Stop()
	run := func() {
		if c.HandleKey('@', policy.ShiftMask) {
			t.Fatal("'@' eaten")
		}
		for _, ch := range []uint32{'k', 'y', 'l', 'e', '.', 'z'} {
			if c.HandleKey(ch, 0) {
				t.Fatalf("%q eaten", rune(ch))
			}
		}
		if c.HandleKey(policy.KeyReturn, 0) {
			t.Fatal("Enter eaten")
		}
	}
	if n := testing.AllocsPerRun(100, run); n != 0 {
		t.Fatalf("@ pass-through allocates %v times", n)
	}
}

func TestAtPassThroughRealEngine(t *testing.T) {
	h := newHarness(t, realEngine(t), nil)
	var app strings.Builder
	seen := 0
	flush := func() {
		h.settle()
		c := h.rec.commits()
		app.WriteString(c[seen:])
		seen = len(c)
	}
	press := func(sym, mods uint32) bool {
		eaten := h.c.HandleKey(sym, mods)
		if !eaten && sym >= 0x20 && sym < 0x7f && mods&policy.ReleaseMask == 0 {
			app.WriteByte(byte(sym))
		}
		return eaten
	}
	typeAt := func() {
		if press(policy.KeyShiftL, policy.ShiftMask) || press('@', policy.ShiftMask) || press(policy.KeyShiftL, policy.ReleaseMask) {
			t.Fatal("idle '@' sequence eaten")
		}
		flush()
	}

	// Chinese before '@', then @kyle.z_1 + Enter (Google Sheets people chip),
	// then Chinese again.
	h.typ("nihao ")
	flush()
	typeAt()
	for _, k := range []struct {
		sym  uint32
		mods uint32
	}{
		{policy.KeyShiftL, policy.ShiftMask}, {'K', policy.ShiftMask}, {policy.KeyShiftL, policy.ReleaseMask},
		{'y', 0}, {'l', 0}, {'e', 0}, {'.', 0}, {'z', 0},
		{policy.KeyShiftL, policy.ShiftMask}, {'_', policy.ShiftMask}, {policy.KeyShiftL, policy.ReleaseMask},
		{'1', 0},
	} {
		if press(k.sym, k.mods) {
			t.Fatalf("after '@', key %#x was eaten (preedit %q)", k.sym, h.rec.preedit)
		}
	}
	if h.rec.preedit != "" || h.rec.cands != 0 {
		t.Fatalf("composition opened during @ mention: preedit %q, cands %d", h.rec.preedit, h.rec.cands)
	}
	if press(policy.KeyReturn, 0) {
		t.Fatal("Enter after @ mention eaten")
	}
	flush()
	if h.c.ascii {
		t.Fatal("Shift+@/K/_ toggled English mode")
	}
	h.typ("nihao ")
	flush()
	if got := app.String(); got != "你好@Kyle.z_1你好" {
		t.Fatalf("got %q, want %q", got, "你好@Kyle.z_1你好")
	}

	// Deleting '@' with Backspace resumes Chinese immediately.
	typeAt()
	if press(policy.KeyBackSpace, 0) {
		t.Fatal("Backspace eaten")
	}
	h.typ("nihao ")
	flush()
	if !strings.HasSuffix(app.String(), "@你好") {
		t.Fatalf("after Backspace deleting '@', got %q", app.String())
	}

	// Comma after @mention commits Chinese comma and exits pass-through.
	typeAt()
	if press('a', 0) {
		t.Fatal("'a' after '@' eaten")
	}
	if !press(',', 0) {
		t.Fatal("',' after @a not eaten")
	}
	flush()
	if !strings.HasSuffix(app.String(), "@a，") {
		t.Fatalf("comma after @a got %q", app.String())
	}

	// '@' typed inside an active composition stays in Rime's email recognizer.
	h.typ("abc")
	h.settle()
	if !h.c.HandleKey('@', policy.ShiftMask) {
		t.Fatal("composing '@' passed instead of staying in Rime")
	}
	h.settle()
	if !h.c.composing {
		t.Fatal("abc@ did not stay composing in email recognizer")
	}
	h.c.HandleKey(policy.KeyEscape, 0)
	h.settle()
}
