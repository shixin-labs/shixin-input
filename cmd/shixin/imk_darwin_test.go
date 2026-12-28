package main

import (
	"testing"

	"github.com/ebitengine/purego/objc"

	"shixin/internal/client"
	"shixin/internal/keymap"
)

func TestStaleDeactivateAndCommitDoNotTearDownNewClient(t *testing.T) {
	oldCore, oldClient := core, imkClient
	core = client.New(client.Options{}, frontApplier{})
	imkClient = 0x2000
	t.Cleanup(func() {
		core = oldCore
		imkClient = oldClient
	})

	// Stale deactivateServer: from the previous app's IMK controller after
	// activateServer: has already switched imkClient to the new app.
	deactivateServer(0, 0, objc.ID(0x1000))
	if imkClient != 0x2000 {
		t.Fatalf("stale deactivateServer cleared active client: got %#x, want 0x2000", imkClient)
	}

	// Stale commitComposition: from the previous app must neither switch
	// imkClient back nor disturb the active client.
	commitComposition(0, 0, objc.ID(0x1000))
	if imkClient != 0x2000 {
		t.Fatalf("stale commitComposition changed active client: got %#x, want 0x2000", imkClient)
	}

	// commitComposition: with no active client is a safe no-op.
	imkClient = 0
	commitComposition(0, 0, objc.ID(0x2000))
	if imkClient != 0 {
		t.Fatalf("commitComposition with no client adopted %#x", imkClient)
	}
}

func TestShortcutModifierPassesWithoutEngine(t *testing.T) {
	old := core
	core = client.New(client.Options{}, frontApplier{})
	t.Cleanup(func() { core = old })
	for _, c := range []struct {
		code uint16
		flag uint64
	}{
		{55, keymap.MacFlagCommand}, {54, keymap.MacFlagCommand},
		{58, keymap.MacFlagOption}, {61, keymap.MacFlagOption},
		{keymap.MacCapsLock, keymap.MacFlagCapsLock},
	} {
		for _, flag := range []uint64{c.flag, 0} {
			if handleModifier(c.code, flag) {
				t.Errorf("modifier %d flags %#x eaten", c.code, flag)
			}
		}
	}
	if got := core.Stats().Keys; got != 0 {
		t.Fatalf("%d unwatched modifier events sent to the client key path", got)
	}
	if n := testing.AllocsPerRun(1000, func() {
		handleModifier(55, keymap.MacFlagCommand)
		handleModifier(55, 0)
	}); n != 0 {
		t.Fatalf("%v allocations per modifier press/release", n)
	}
}

func BenchmarkModifierSpacingReset(b *testing.B) {
	old := core
	core = client.New(client.Options{}, frontApplier{})
	b.Cleanup(func() { core = old })
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		handleModifier(55, keymap.MacFlagCommand)
		handleModifier(55, 0)
	}
}
