package main

import (
	"fmt"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Auto spacing's macOS sources (DESIGN §7.1): the events that reset it, and
// reading the character before the caret from the app.

var (
	selMarkedRange      = objc.RegisterName("markedRange")
	selSelectedRange    = objc.RegisterName("selectedRange")
	selAttrSubstring    = objc.RegisterName("attributedSubstringFromRange:")
	selString           = objc.RegisterName("string")
	selLength           = objc.RegisterName("length")
	selCharacterAtIndex = objc.RegisterName("characterAtIndex:")

	poolPush, poolPop uintptr // objc_autoreleasePool{Push,Pop}
	poolArgs          [1]uintptr

	mouseBlock, activationBlock, sleepBlock objc.Block // kept alive: AppKit holds copies
	distCallback                            uintptr    // CFNotificationCallback for distributed notifications
	frontTIS                                *tisAPI

	secureRestoreRunner struct {
		state    secureSourceRestore // main thread only
		callback uintptr
		args     [3]uintptr // immutable after startup; shared with the timer goroutine
		timer    *time.Timer
	}
)

// send2 is send for methods returning a two-word struct (NSRange), which
// comes back in two registers.
func send2(id uintptr, sel objc.SEL, a ...uintptr) (uintptr, uintptr) {
	msgArgs[0], msgArgs[1] = id, uintptr(sel)
	n := 2 + copy(msgArgs[2:], a)
	r1, r2, _ := purego.SyscallN(msgSend, msgArgs[:n]...)
	return r1, r2
}

// TextBefore implements client.TextReader: the character before the
// caret, or before the marked text while composing. The spacer calls it at
// most once per boundary and stops for an app that is slow or can't answer.
func (frontApplier) TextBefore() (rune, bool) {
	if imkClient == 0 {
		return 0, false
	}
	pool, _, _ := purego.SyscallN(poolPush)
	r, ok := textBefore()
	poolArgs[0] = pool
	purego.SyscallN(poolPop, poolArgs[:]...)
	return r, ok
}

func textBefore() (rune, bool) {
	loc, n := send2(imkClient, selMarkedRange)
	if loc == nsNotFound || n == 0 {
		loc, _ = send2(imkClient, selSelectedRange)
	}
	switch {
	case loc == nsNotFound:
		return 0, false
	case loc == 0:
		return 0, true
	}
	c, ok := charAt(loc - 1)
	if !ok {
		return 0, false
	}
	if utf16.IsSurrogate(rune(c)) {
		hi, ok := uint16(0), false
		if loc >= 2 {
			hi, ok = charAt(loc - 2)
		}
		r := utf16.DecodeRune(rune(hi), rune(c))
		return r, ok && r != 0xfffd
	}
	return rune(c), true
}

// debugRanges logs, in debug mode only, what the app reports after Shixin
// sets marked text or inserts text: its marked and selected ranges and the
// kind of character before them. It logs lengths and character classes,
// never the text.
func debugRanges(op string, text []byte) {
	pool, _, _ := purego.SyscallN(poolPush)
	defer func() { poolArgs[0] = pool; purego.SyscallN(poolPop, poolArgs[:]...) }()
	mloc, mlen := send2(imkClient, selMarkedRange)
	sloc, slen := send2(imkClient, selSelectedRange)
	r, ok := textBefore()
	kind := "unknown"
	switch {
	case !ok:
	case r == 0:
		kind = "start"
	case r == ' ':
		kind = "space"
	case r < 0x80 && (r|0x20 >= 'a' && r|0x20 <= 'z'):
		kind = "latin letter"
	case r >= 0x4e00 && r <= 0x9fff:
		kind = "han"
	default:
		kind = "other"
	}
	logf("debug: %s %d units; marked %s selected %s; before: %s", op, utf16Len(text), debugRange(mloc, mlen), debugRange(sloc, slen), kind)
}

func debugRange(loc, n uintptr) string {
	if loc == nsNotFound {
		return "none"
	}
	return fmt.Sprintf("{%d,%d}", loc, n)
}

// charAt reads one UTF-16 unit of the client's text.
func charAt(i uintptr) (uint16, bool) {
	as := send(imkClient, selAttrSubstring, i, 1) // NSRange{i, 1}
	if as == 0 {
		return 0, false
	}
	s := send(as, selString)
	if s == 0 || send(s, selLength) == 0 {
		return 0, false
	}
	return uint16(send(s, selCharacterAtIndex, 0)), true
}

// Observer tokens for distributed notifications; CF passes them back.
const (
	observeLock = iota + 1
	observeSource
)

func dispatchSecureRestore() {
	purego.SyscallN(dispatchAsyncF, secureRestoreRunner.args[:]...)
}

func scheduleSecureRestore(d time.Duration) {
	if secureRestoreRunner.timer != nil {
		secureRestoreRunner.timer.Reset(d)
	}
}

func stopSecureRestoreTimer() {
	if secureRestoreRunner.timer != nil {
		secureRestoreRunner.timer.Stop()
	}
}

func disarmSecureRestore() {
	secureRestoreRunner.state.disarm()
	stopSecureRestoreTimer()
}

func noteShixinActive() {
	secureRestoreRunner.state.noteShixinActive()
	stopSecureRestoreTimer()
}

// checkSecureRestore returns to 拾新 once macOS releases Secure Event Input
// after a password-field switch to an ASCII-capable source. Main thread only;
// no-op when disarmed.
func checkSecureRestore(scheduleIfStillSecure time.Duration) {
	if !secureRestoreRunner.state.isArmed() || frontTIS == nil {
		return
	}
	now := time.Now()
	restore, keepPolling := secureRestoreRunner.state.pollCheck(secureInputEnabled(), now, frontTIS.current)
	if !restore {
		switch {
		case scheduleIfStillSecure > 0 && secureRestoreRunner.state.isArmed():
			delay := scheduleIfStillSecure
			if keepPolling && secureRestorePollInterval < delay {
				delay = secureRestorePollInterval
			}
			scheduleSecureRestore(delay)
		case keepPolling:
			scheduleSecureRestore(secureRestorePollInterval)
		default:
			stopSecureRestoreTimer()
		}
		return
	}
	selected := frontTIS.trySelectID(inputMode)
	cur := frontTIS.current()
	stillSecure := secureInputEnabled()
	if debug {
		logf("debug: auto-return to %s: selected %v, current %s, secure %v", inputMode, selected, cur, stillSecure)
	}
	if secureRestoreRunner.state.finishRestore(selected, cur, stillSecure, now) {
		scheduleSecureRestore(secureRestorePollInterval)
	} else {
		stopSecureRestoreTimer()
	}
}

// installSpacingResets subscribes to everything that may move the caret or
// change the text without a key reaching Shixin. Reset handlers set a flag
// (client.ResetSpacing); an input-source switch also finishes marked text and
// arms auto-return if macOS switched to an ASCII source for a password field.
// Global mouse monitors need no permission; key monitors would. Main thread,
// once.
func installSpacingResets() {
	frontTIS = loadTIS()
	cur, _ := frontTIS.currentInfo()
	secureRestoreRunner.state.init(inputMode, cur)
	secureRestoreRunner.callback = purego.NewCallback(func(uintptr) uintptr {
		checkSecureRestore(0)
		return 0
	})
	secureRestoreRunner.args = [3]uintptr{mainQueue, 0, secureRestoreRunner.callback}
	secureRestoreRunner.timer = time.AfterFunc(time.Hour, dispatchSecureRestore)
	secureRestoreRunner.timer.Stop()

	mouseBlock = objc.NewBlock(func(objc.Block, objc.ID) {
		core.ResetSpacing()
		dismissModeBubble()
		checkSecureRestore(secureRestoreClickDelay)
	})
	activationBlock = objc.NewBlock(func(objc.Block, objc.ID) {
		core.ResetSpacing()
		dismissModeBubble()
		secureOwnerReset.Store(true)
		checkSecureRestore(secureRestoreClickDelay)
	})
	sleepBlock = objc.NewBlock(func(objc.Block, objc.ID) {
		core.ResetSpacing()
		dismissModeBubble()
		disarmSecureRestore()
	})

	// Left, right and other mouse-down anywhere: in the text, another
	// window, a menu, the Dock. Never mouse moves.
	const mouseDown = 1<<1 | 1<<3 | 1<<25
	objc.ID(objc.GetClass("NSEvent")).Send(objc.RegisterName("addGlobalMonitorForEventsMatchingMask:handler:"), uint64(mouseDown), mouseBlock)

	opMainQueue := objc.ID(objc.GetClass("NSOperationQueue")).Send(objc.RegisterName("mainQueue"))
	observe := func(center objc.ID, name string, block objc.Block) {
		center.Send(objc.RegisterName("addObserverForName:object:queue:usingBlock:"), objc.ID(cstring(name)), objc.ID(0), opMainQueue, block)
	}
	// The AppKit constants' values are their names.
	ws := objc.ID(objc.GetClass("NSWorkspace")).Send(objc.RegisterName("sharedWorkspace")).Send(objc.RegisterName("notificationCenter"))
	for _, name := range []string{
		"NSWorkspaceDidActivateApplicationNotification",
		"NSWorkspaceActiveSpaceDidChangeNotification",
	} {
		observe(ws, name, activationBlock)
	}
	for _, name := range []string{
		"NSWorkspaceScreensDidSleepNotification",
		"NSWorkspaceWillSleepNotification",
		"NSWorkspaceSessionDidResignActiveNotification",
	} {
		observe(ws, name, sleepBlock)
	}
	// Distributed notifications go through CF to ask for immediate
	// delivery: the default behavior (and the block API's) holds them while
	// the process is inactive, and an input method's process always is.
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	must(err)
	carbon, err := purego.Dlopen("/System/Library/Frameworks/Carbon.framework/Carbon", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	must(err)
	getCenter, err := purego.Dlsym(cf, "CFNotificationCenterGetDistributedCenter")
	must(err)
	addObserver, err := purego.Dlsym(cf, "CFNotificationCenterAddObserver")
	must(err)
	sourceChanged, err := purego.Dlsym(carbon, "kTISNotifySelectedKeyboardInputSourceChanged")
	must(err)
	distCallback = purego.NewCallback(func(center, observer, name, object, info uintptr) uintptr {
		core.ResetSpacing()
		dismissModeBubble()
		if observer == observeLock {
			disarmSecureRestore()
			return 0
		}
		if observer != observeSource {
			return 0
		}
		cur, asciiCapable := frontTIS.currentInfo()
		if cur == inputMode {
			secureRestoreRunner.state.sourceChanged(cur, asciiCapable, false, time.Now())
			stopSecureRestoreTimer()
			// macOS shows only the 拾 icon for the switch: add the mode.
			selectModeIndicator()
			return 0
		}
		if secureRestoreRunner.state.sourceChanged(cur, asciiCapable, secureInputEnabled(), time.Now()) {
			if debug {
				logf("debug: secure input switched source to %s; armed auto-return", cur)
			}
			scheduleSecureRestore(secureRestorePollInterval)
		} else if !secureRestoreRunner.state.isArmed() {
			stopSecureRestoreTimer()
		}
		// macOS 26 doesn't call deactivateServer: when another process
		// switches the input source (TISSelectInputSource): finish the
		// composition here, as Squirrel's finalizeStrandedComposition
		// does. A menu switch has already deactivated, and finishInput
		// does nothing then.
		finishInput()
		return 0
	})
	center, _, _ := purego.SyscallN(getCenter)
	const deliverImmediately = 4 // CFNotificationSuspensionBehaviorDeliverImmediately
	for _, o := range []struct{ observer, name uintptr }{
		{observeLock, cstring("com.apple.screenIsLocked")},
		{observeSource, **(**uintptr)(unsafe.Pointer(&sourceChanged))}, // the constant's CFString
	} {
		purego.SyscallN(addObserver, center, o.observer, distCallback, o.name, 0, deliverImmediately)
	}
}
