package main

import "time"

const (
	// secureRestorePollInterval is how often the front checks
	// IsSecureEventInputEnabled while armed (after macOS switched from 拾新
	// to an ASCII-capable source for a password field), so keyboard-only
	// exits (Enter or Tab) also restore 拾新. Polling stops after
	// secureRestorePollTTL and never runs when disarmed.
	secureRestorePollInterval = 250 * time.Millisecond
	secureRestorePollTTL      = 30 * time.Second

	// secureRestoreEventTTL bounds how long app activation or mouse-down
	// events can still restore 拾新 after polling stops (for example, a long
	// password prompt or a browser tab that delayed releasing secure input).
	secureRestoreEventTTL = 10 * time.Minute

	// secureRestoreClickDelay gives the target app time to process a
	// mouse-down or activation and release Secure Event Input before checking.
	secureRestoreClickDelay = 150 * time.Millisecond
)

// secureSourceRestore remembers when macOS automatically switched from 拾新
// to an ASCII-capable keyboard layout during Secure Event Input (password
// fields), so the front can reselect 拾新 once secure input ends (DESIGN §5.5).
// All methods run on the main thread.
type secureSourceRestore struct {
	shixinID    string
	wasShixin   bool
	armed       bool
	romanSource string
	armedAt     time.Time
}

func (s *secureSourceRestore) init(shixinID, current string) {
	s.shixinID = shixinID
	s.wasShixin = current != "" && current == shixinID
	s.disarm()
}

func (s *secureSourceRestore) noteShixinActive() {
	s.wasShixin = true
	s.disarm()
}

func (s *secureSourceRestore) disarm() {
	s.armed = false
	s.romanSource = ""
	s.armedAt = time.Time{}
}

func (s *secureSourceRestore) isArmed() bool { return s.armed }

// sourceChanged records a keyboard input-source notification. It returns true
// when the transition newly arms auto-return.
func (s *secureSourceRestore) sourceChanged(current string, asciiCapable, secureEnabled bool, now time.Time) bool {
	if current != "" && current == s.shixinID {
		s.wasShixin = true
		s.disarm()
		return false
	}
	if s.wasShixin {
		s.wasShixin = false
		if secureEnabled && asciiCapable && current != "" {
			s.armed = true
			s.romanSource = current
			s.armedAt = now
			return true
		}
		s.disarm()
		return false
	}
	// If the user explicitly switches away from the ASCII source macOS chose
	// (e.g. to another layout or input method), respect that choice.
	if s.armed && current != s.romanSource {
		s.disarm()
	}
	return false
}

// pollCheck evaluates whether Shixin should be reselected now. It checks
// expiration and secureEnabled before querying current so ticks while typing
// a password never call TIS.
func (s *secureSourceRestore) pollCheck(secureEnabled bool, now time.Time, current func() string) (restore, keepPolling bool) {
	if !s.armed {
		return false, false
	}
	age := now.Sub(s.armedAt)
	if age < 0 || age >= secureRestoreEventTTL {
		s.disarm()
		return false, false
	}
	if secureEnabled {
		return false, age < secureRestorePollTTL
	}
	cur := current()
	if cur != "" && cur == s.shixinID {
		s.wasShixin = true
		s.disarm()
		return false, false
	}
	if cur != s.romanSource {
		s.disarm()
		return false, false
	}
	return true, false
}

// finishRestore records the outcome of calling TISSelectInputSource. On
// success, or if macOS refuses while secure input is off, it disarms so
// Shixin never loops trying to select itself. If secure input turned back on
// concurrently (e.g. tabbing into a confirmation password field), it stays
// armed within the TTL.
func (s *secureSourceRestore) finishRestore(selected bool, current string, secureEnabled bool, now time.Time) (keepPolling bool) {
	if current != "" && current == s.shixinID {
		s.wasShixin = true
		s.disarm()
		return false
	}
	if selected {
		s.disarm()
		return false
	}
	age := now.Sub(s.armedAt)
	if secureEnabled && s.armed && current == s.romanSource && age >= 0 && age < secureRestoreEventTTL {
		return age < secureRestorePollTTL
	}
	s.disarm()
	return false
}
