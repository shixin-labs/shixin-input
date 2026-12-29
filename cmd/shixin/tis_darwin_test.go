package main

import (
	"runtime"
	"testing"
)

// Read-only verification of TIS symbol loading and current-source metadata;
// never registers, enables, disables or selects an input source on the host.
func TestTISCurrentInfo(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tis := loadTIS()
	if tis.propASCIICapable == 0 {
		t.Fatal("kTISPropertyInputSourceIsASCIICapable was not loaded")
	}
	id, ascii := tis.currentInfo()
	t.Logf("current TIS input source: %q (asciiCapable=%v)", id, ascii)
	if id != "" && tis.current() != id {
		t.Fatalf("current() = %q, want %q", tis.current(), id)
	}
	if tis.gostr(0) != "" {
		t.Fatal("gostr(0) should return empty string")
	}
}
