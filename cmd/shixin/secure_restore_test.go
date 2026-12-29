package main

import (
	"testing"
	"time"
)

func TestSecureSourceRestoreLifecycle(t *testing.T) {
	const (
		shixin = bundleID + ".Hans"
		abc    = "com.apple.keylayout.ABC"
		us     = "com.apple.keylayout.US"
		pinyin = "com.apple.inputmethod.SCIM.ITABC"
	)
	now := time.Unix(1e9, 0)

	var s secureSourceRestore
	s.init(shixin, shixin)
	if s.isArmed() {
		t.Fatal("armed at init")
	}

	// Entering a password field: macOS switches from 拾新 to ABC while
	// Secure Event Input is enabled.
	if !s.sourceChanged(abc, true, true, now) || !s.isArmed() {
		t.Fatal("expected password-field switch to arm auto-return")
	}

	// While secure input stays on, pollCheck does not query TIS and keeps
	// polling within secureRestorePollTTL.
	tisCalls := 0
	cur := abc
	getCur := func() string { tisCalls++; return cur }

	restore, keep := s.pollCheck(true, now.Add(time.Second), getCur)
	if restore || !keep || tisCalls != 0 {
		t.Fatalf("during password: restore=%v keep=%v tisCalls=%d; want false true 0", restore, keep, tisCalls)
	}

	// Duplicate notification for the same ASCII source keeps it armed.
	if s.sourceChanged(abc, true, true, now.Add(2*time.Second)) || !s.isArmed() {
		t.Fatal("duplicate ABC notification should keep armed without re-arming")
	}

	// Leaving the password field (secure input off): restore 拾新.
	restore, keep = s.pollCheck(false, now.Add(3*time.Second), getCur)
	if !restore || keep || tisCalls != 1 {
		t.Fatalf("after password: restore=%v keep=%v tisCalls=%d; want true false 1", restore, keep, tisCalls)
	}

	// Successful TISSelectInputSource disarms and remembers 拾新 is active.
	if s.finishRestore(true, shixin, false, now.Add(3*time.Second)) || s.isArmed() {
		t.Fatal("expected disarm after successful restore")
	}

	// A subsequent manual switch to ABC (secure input off) must NOT re-arm.
	if s.sourceChanged(abc, true, false, now.Add(4*time.Second)) || s.isArmed() {
		t.Fatal("manual switch to ABC after restore must not arm")
	}

	// Switching back to 拾新, then to a non-ASCII IME even while secure input
	// is on, must NOT arm.
	s.sourceChanged(shixin, false, false, now.Add(5*time.Second))
	if s.sourceChanged(pinyin, false, true, now.Add(6*time.Second)) || s.isArmed() {
		t.Fatal("non-ASCII source switch must not arm")
	}

	// Manual switch from ABC to U.S. while armed disarms so we respect the user.
	s.sourceChanged(shixin, false, false, now.Add(7*time.Second))
	if !s.sourceChanged(abc, true, true, now.Add(8*time.Second)) {
		t.Fatal("expected arm")
	}
	s.sourceChanged(us, true, false, now.Add(9*time.Second))
	if s.isArmed() {
		t.Fatal("manual switch to another ASCII layout should disarm")
	}
}

func TestSecureSourceRestorePollingBoundsAndExpiry(t *testing.T) {
	const (
		shixin = bundleID + ".Hans"
		abc    = "com.apple.keylayout.ABC"
	)
	now := time.Unix(1e9, 0)
	var s secureSourceRestore
	s.init(shixin, shixin)
	s.sourceChanged(abc, true, true, now)

	// Past secureRestorePollTTL, polling stops, but event-driven checks remain
	// armed until secureRestoreEventTTL.
	restore, keep := s.pollCheck(true, now.Add(secureRestorePollTTL), func() string { return abc })
	if restore || keep || !s.isArmed() {
		t.Fatalf("at poll TTL: restore=%v keep=%v armed=%v; want false false true", restore, keep, s.isArmed())
	}

	// If secure input clears before event TTL (e.g. closing a stuck browser
	// tab minutes later and switching to Slack), activation still restores.
	restore, keep = s.pollCheck(false, now.Add(secureRestoreEventTTL-time.Second), func() string { return abc })
	if !restore || keep {
		t.Fatalf("before event TTL: restore=%v keep=%v; want true false", restore, keep)
	}

	// Past event TTL, it disarms cleanly.
	restore, keep = s.pollCheck(false, now.Add(secureRestoreEventTTL), func() string { return abc })
	if restore || keep || s.isArmed() {
		t.Fatalf("at event TTL: restore=%v keep=%v armed=%v; want false false false", restore, keep, s.isArmed())
	}
}

func TestSecureSourceRestoreFinishEdgeCases(t *testing.T) {
	const (
		shixin = bundleID + ".Hans"
		abc    = "com.apple.keylayout.ABC"
	)
	now := time.Unix(1e9, 0)

	t.Run("refused while secure off disarms without loop", func(t *testing.T) {
		var s secureSourceRestore
		s.init(shixin, shixin)
		s.sourceChanged(abc, true, true, now)
		if keep := s.finishRestore(false, abc, false, now.Add(time.Second)); keep || s.isArmed() {
			t.Fatalf("refused while non-secure: keep=%v armed=%v; want false false", keep, s.isArmed())
		}
	})

	t.Run("secure re-enabled concurrently stays armed", func(t *testing.T) {
		var s secureSourceRestore
		s.init(shixin, shixin)
		s.sourceChanged(abc, true, true, now)
		if keep := s.finishRestore(false, abc, true, now.Add(time.Second)); !keep || !s.isArmed() {
			t.Fatalf("concurrent secure re-enable: keep=%v armed=%v; want true true", keep, s.isArmed())
		}
	})

	t.Run("async select success disarms and notification restores wasShixin", func(t *testing.T) {
		var s secureSourceRestore
		s.init(shixin, shixin)
		s.sourceChanged(abc, true, true, now)
		if keep := s.finishRestore(true, abc, false, now.Add(time.Second)); keep || s.isArmed() {
			t.Fatalf("async select: keep=%v armed=%v; want false false", keep, s.isArmed())
		}
		// Notification arrives confirming 拾新.
		s.sourceChanged(shixin, false, false, now.Add(2*time.Second))
		// A later password field arms again.
		if !s.sourceChanged(abc, true, true, now.Add(3*time.Second)) {
			t.Fatal("expected subsequent password field to arm")
		}
	})

	t.Run("noteShixinActive after non-shixin init arms next password field", func(t *testing.T) {
		var s secureSourceRestore
		s.init(shixin, abc)
		s.noteShixinActive()
		if !s.sourceChanged(abc, true, true, now) {
			t.Fatal("expected arm after noteShixinActive")
		}
	})

	t.Run("disarm on screen lock or sleep", func(t *testing.T) {
		var s secureSourceRestore
		s.init(shixin, shixin)
		s.sourceChanged(abc, true, true, now)
		s.disarm()
		if s.isArmed() {
			t.Fatal("expected disarm")
		}
	})
}

func TestSecureSourceRestoreDoesNotAllocate(t *testing.T) {
	const (
		shixin = bundleID + ".Hans"
		abc    = "com.apple.keylayout.ABC"
	)
	now := time.Unix(1e9, 0)
	var s secureSourceRestore
	s.init(shixin, shixin)
	getCur := func() string { return abc }

	if n := testing.AllocsPerRun(1000, func() {
		s.pollCheck(false, now, getCur)
	}); n != 0 {
		t.Fatalf("%v allocations per disarmed check", n)
	}

	s.sourceChanged(abc, true, true, now)
	if n := testing.AllocsPerRun(1000, func() {
		s.pollCheck(true, now, getCur)
	}); n != 0 {
		t.Fatalf("%v allocations per armed secure poll", n)
	}
}
