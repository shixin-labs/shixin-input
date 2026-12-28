package main

import (
	"math"
	"testing"
)

func TestCandidateCardBounds(t *testing.T) {
	for _, tt := range []struct {
		work candidateRect
		w, h float32
	}{
		{candidateRect{W: 1920, H: 1080}, 1376, 536},
		{candidateRect{W: 800, H: 480}, 800, 480},
		{candidateRect{W: 1000, H: 768}, 1000, 536},
	} {
		w, h := candidateCardBounds(tt.work, 1400, 560, 12)
		if w != tt.w || h != tt.h {
			t.Fatalf("work %+v: viewport %v×%v, want %v×%v", tt.work, w, h, tt.w, tt.h)
		}
		x, y := candidatePosition(candidateRect{X: tt.work.W - 1, Y: 1}, tt.work, float64(w), float64(h), tt.work.H, 12)
		if float64(x)+12 < 0 || float64(x)+12+float64(w) > tt.work.W || float64(y)+12 < 0 || float64(y)+12+float64(h) > tt.work.H {
			t.Fatalf("bounded card lies outside work area: %d,%d %v×%v", x, y, w, h)
		}
	}
}

func TestCandidatePosition(t *testing.T) {
	work := candidateRect{0, 40, 1000, 740}
	for _, tt := range []struct {
		name          string
		caret, work   candidateRect
		width, height float64
		x, y          int
	}{
		{"below", candidateRect{100, 400, 0, 20}, work, 300, 60, 88, 392},
		{"right", candidateRect{980, 400, 0, 20}, work, 300, 60, 688, 392},
		{"bottom", candidateRect{100, 45, 0, 20}, work, 300, 60, 88, 659},
		{"both", candidateRect{980, 45, 0, 20}, work, 300, 60, 688, 659},
		{"left display", candidateRect{-10, 150, 0, 24}, candidateRect{-1200, 140, 1200, 836}, 300, 100, -312, 510},
		{"above display", candidateRect{1080, 830, 0, 18}, candidateRect{100, 820, 1000, 650}, 250, 80, 838, -144},
		{"zero caret height", candidateRect{100, 45, 0, 0}, work, 300, 60, 88, 679},
		{"vertical", candidateRect{980, 120, 0, 20}, work, 180, 400, 808, 244},
		{"no room either side", candidateRect{100, 400, 0, 20}, work, 300, 700, 88, 8},
		{"oversized", candidateRect{980, 45, 0, 20}, work, 1100, 800, -12, -52},
	} {
		t.Run(tt.name, func(t *testing.T) {
			x, y := candidatePosition(tt.caret, tt.work, tt.width, tt.height, 800, 12)
			if x != tt.x || y != tt.y {
				t.Fatalf("position (%d, %d), want (%d, %d)", x, y, tt.x, tt.y)
			}
		})
	}
}

func TestCandidateScreenAt(t *testing.T) {
	screens := []candidateScreen{
		{frame: candidateRect{0, 0, 1000, 800}},
		{frame: candidateRect{-1200, 100, 1200, 900}},
		{frame: candidateRect{100, 800, 1000, 700}},
	}
	for _, tt := range []struct {
		name  string
		caret candidateRect
		want  int
	}{
		{"main", candidateRect{990, 20, 0, 0}, 0},
		{"left", candidateRect{-10, 150, 0, 24}, 1},
		{"above", candidateRect{1080, 830, 0, 18}, 2},
		{"gap", candidateRect{-10, 50, 0, 0}, 0},
		{"boundary", candidateRect{100, 800, 0, 0}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := candidateScreenAt(tt.caret, screens); got != tt.want {
				t.Fatalf("screen %d, want %d", got, tt.want)
			}
		})
	}
}

func TestModeBesideBadge(t *testing.T) {
	work := candidateRect{0, 0, 1000, 800}
	caret := candidateRect{500, 400, 1, 20}
	r := modeBesideBadge(caret, work, 26)
	if r.X != 520 || r.Y != caret.Y || r.H != caret.H {
		t.Fatalf("beside the badge: %+v", r)
	}
	// At the right edge the bubble moves to the badge's left, still clear of it.
	caret.X = 980
	if r := modeBesideBadge(caret, work, 26); r.X != 980-20-26 {
		t.Fatalf("at the right edge: %+v", r)
	}
}

func TestUsableCaret(t *testing.T) {
	screens := []candidateScreen{
		{frame: candidateRect{0, 0, 1512, 982}, work: candidateRect{0, 0, 1512, 950}},
		{frame: candidateRect{1512, -400, 2560, 1440}, work: candidateRect{1512, -400, 2560, 1415}},
	}
	nan, inf := math.NaN(), math.Inf(1)
	for _, tt := range []struct {
		name  string
		caret candidateRect
		want  bool
	}{
		{"caret", candidateRect{300, 500, 0, 18}, true},
		{"second display", candidateRect{2500, 200, 1, 20}, true},
		{"origin with a line", candidateRect{0, 0, 0, 18}, true},
		{"just past an edge", candidateRect{-20, 500, 0, 18}, true},
		{"zero rect", candidateRect{}, false},
		{"NaN", candidateRect{nan, 500, 0, 18}, false},
		{"NaN height", candidateRect{300, 500, 0, nan}, false},
		{"infinite", candidateRect{inf, 500, 0, 18}, false},
		{"off every screen", candidateRect{-5000, 500, 0, 18}, false},
		{"far below", candidateRect{300, -3000, 0, 18}, false},
	} {
		if got := usableCaret(tt.caret, screens); got != tt.want {
			t.Errorf("%s: usable %v, want %v", tt.name, got, tt.want)
		}
	}
	if !usableCaret(candidateRect{300, 500, 0, 18}, nil) || usableCaret(candidateRect{}, nil) {
		t.Error("without screens, only the zero rect is unusable")
	}
	if c := fallbackCaret(screens); !usableCaret(c, screens) || c.X != 756 {
		t.Errorf("fallback %+v is not on the main screen", c)
	}
}

// A NaN caret is kept at the work area's corner: converting NaN to an int
// is not defined, and on amd64 puts the window off every screen.
func TestCandidatePositionNaN(t *testing.T) {
	work := candidateRect{0, 40, 1000, 740}
	nan := math.NaN()
	for _, tt := range []struct {
		caret candidateRect
		x, y  int
	}{
		{candidateRect{nan, 400, 0, 20}, -12, 372},
		{candidateRect{100, nan, 0, 20}, 88, -8},
		{candidateRect{nan, nan, nan, nan}, -12, -8},
	} {
		if x, y := candidatePosition(tt.caret, work, 300, 60, 780, 12); x != tt.x || y != tt.y {
			t.Errorf("caret %+v: position %d,%d, want %d,%d", tt.caret, x, y, tt.x, tt.y)
		}
	}
}

// The flyout stays strictly inside its screen's frame at a constant per-screen
// size, and the panel offset inside it places the card at the exact position
// chosen by candidatePosition.
func TestCandidateWindowLayout(t *testing.T) {
	// A 1800×1169 built-in display, and a 2560×1440 display to its right.
	builtIn := candidateScreen{frame: candidateRect{0, 0, 1800, 1169}, work: candidateRect{57, 0, 1743, 1130}}
	second := candidateScreen{frame: candidateRect{1800, -271, 2560, 1440}, work: candidateRect{1800, -271, 2560, 1415}}
	screens := []candidateScreen{builtIn, second}
	const pad, canvasW, canvasH = 12, 1400, 560

	// Growing the card from 1-char to 2-char/multi-char candidates near the
	// right, bottom, or bottom-right edge must keep the flyout's bounds (and
	// especially its size) unchanged so CAMetalLayer never resizes or masks.
	for _, caret := range []candidateRect{
		{1650, 500, 1, 18},  // near right edge
		{1780, 500, 1, 18},  // flush right edge
		{909, 105, 1, 18},   // near bottom edge (the 2026-11 Slack case)
		{1720, 80, 1, 18},   // bottom-right corner
		{698, 79, 1, 18},    // lower-middle right-spanning case
		{60, 1100, 1, 18},   // top-left corner
		{4200, 100, 1, 18},  // second display right edge
	} {
		b1, off1, si1, ok := candidateWindowLayout(caret, screens, 232, 60, canvasW, canvasH, pad)
		if !ok {
			t.Fatal("layout failed")
		}
		b2, off2, si2, ok := candidateWindowLayout(caret, screens, 420, 60, canvasW, canvasH, pad)
		if !ok {
			t.Fatal("second layout failed")
		}
		b3, _, si3, ok := candidateWindowLayout(caret, screens, 600, 260, canvasW, canvasH, pad)
		if !ok {
			t.Fatal("third layout failed")
		}
		if si1 != si2 || si1 != si3 {
			t.Fatalf("caret %+v changed screen: %d -> %d -> %d", caret, si1, si2, si3)
		}
		if b1.W != b2.W || b1.H != b2.H || b1.W != b3.W || b1.H != b3.H {
			t.Fatalf("caret %+v resized canvas on card growth: %+v -> %+v -> %+v", caret, b1, b2, b3)
		}
		var mask candidateSurfaceMask
		if mask.prepareShowOrResize(true, b1, b2) || mask.prepareShowOrResize(true, b2, b3) {
			t.Fatalf("caret %+v masked visible surface on card growth: %+v -> %+v -> %+v", caret, b1, b2, b3)
		}
		// Near the right edge, the second letter must shift the card left
		// inside the existing window rather than resizing the window.
		if caret.X >= 1650 && caret.X < 1800 {
			if b1 != b2 {
				t.Fatalf("caret %+v moved window near right edge: %+v -> %+v", caret, b1, b2)
			}
			if off2.X >= off1.X {
				t.Fatalf("caret %+v card did not shift left inside window: off1=%+v off2=%+v", caret, off1, off2)
			}
		}
	}

	// Narrow screen smaller than maxW×maxH clamps canvas once to screen size.
	narrow := []candidateScreen{{frame: candidateRect{0, 0, 1000, 480}, work: candidateRect{0, 0, 1000, 450}}}
	b, off, _, ok := candidateWindowLayout(candidateRect{900, 100, 1, 18}, narrow, 300, 60, canvasW, canvasH, pad)
	if !ok || b != (candidateBounds{X: 0, Y: 0, W: 1000, H: 480}) || off.X != 700 {
		t.Fatalf("narrow layout: bounds=%+v off=%+v ok=%v", b, off, ok)
	}
}

// owner is the screen macOS shows a window on when displays have separate
// Spaces: the one holding most of it. win is in top-left global points,
// screens in Cocoa's bottom-left coordinates about the primary screen.
func owner(win candidateRect, screens []candidateScreen, primaryHeight float64) int {
	best, area := -1, 0.0
	for i, s := range screens {
		top := primaryHeight - (s.frame.Y + s.frame.H) // the screen in top-left coordinates
		w := min(win.X+win.W, s.frame.X+s.frame.W) - max(win.X, s.frame.X)
		h := min(win.Y+win.H, top+s.frame.H) - max(win.Y, top)
		if w > 0 && h > 0 && w*h > area {
			best, area = i, w*h
		}
	}
	return best
}

// With a second display anywhere around the first, the candidate window
// placed at any caret belongs to the caret's display, and the panel lies
// on it: a window spanning two displays shows only on the one holding most
// of it, and a full-size canvas there hid the panel.
func TestCandidateWindowStaysOnCaretDisplay(t *testing.T) {
	const primary = 1169
	builtIn := candidateScreen{frame: candidateRect{0, 0, 1800, 1169}, work: candidateRect{57, 0, 1743, 1130}}
	second := func(x, y float64) candidateScreen {
		return candidateScreen{frame: candidateRect{x, y, 2560, 1440}, work: candidateRect{x, y, 2560, 1415}}
	}
	arrangements := map[string][]candidateScreen{
		"right, offset (the report)": {builtIn, second(1800, -271)},
		"left":                       {builtIn, second(-2560, 0)},
		"above":                      {builtIn, second(-380, 1169)},
		"below":                      {builtIn, second(-380, -1440)},
	}
	// The macOS flyout's constants (candidates_darwin.go), here so that
	// this platform-free test builds everywhere.
	const pad, canvasW, canvasH = 12, 1400, 560
	panels := [][2]float64{{232, 60}, {600, 60}, {180, 400}}
	for name, screens := range arrangements {
		for si, s := range screens {
			for fx := 0.0; fx <= 1; fx += 0.05 {
				for fy := 0.0; fy <= 1; fy += 0.05 {
					caret := candidateRect{X: s.work.X + fx*(s.work.W-1), Y: s.work.Y + fy*(s.work.H-20), W: 1, H: 18}
					if candidateScreenAt(caret, screens) != si {
						continue
					}
					for _, p := range panels {
						b, off, gotSI, ok := candidateWindowLayout(caret, screens, p[0], p[1], canvasW, canvasH, pad)
						if !ok || gotSI != si {
							t.Fatalf("%s: caret %+v panel %v: screen %d, want %d", name, caret, p, gotSI, si)
						}
						win := candidateRect{float64(b.X), float64(b.Y), float64(b.W), float64(b.H)}
						if got := owner(win, screens, primary); got != si {
							t.Fatalf("%s: caret %+v panel %v: window %+v shown on screen %d, caret on %d", name, caret, p, win, got, si)
						}
						// Zero pixels of the window may spill outside the caret's display.
						sTop := primary - (s.frame.Y + s.frame.H)
						if win.X < s.frame.X || win.X+win.W > s.frame.X+s.frame.W || win.Y < sTop || win.Y+win.H > sTop+s.frame.H {
							t.Fatalf("%s: caret %+v: window %+v spilled outside screen frame %+v (top %g)", name, caret, win, s.frame, sTop)
						}
						panel := candidateRect{win.X + float64(off.X), win.Y + float64(off.Y), p[0], p[1]}
						if panel.X < win.X || panel.Y < win.Y || panel.X+panel.W > win.X+win.W || panel.Y+panel.H > win.Y+win.H || owner(panel, screens, primary) != si {
							t.Fatalf("%s: caret %+v: panel %+v outside its window %+v or screen", name, caret, panel, win)
						}
					}
				}
			}
		}
	}

	// The reported failure: the old fixed canvas belonged to the other display.
	screens := arrangements["right, offset (the report)"]
	x, y := candidatePosition(candidateRect{698, 79, 1, 18}, builtIn.work, 232, 60, primary, pad)
	if owner(candidateRect{float64(x), float64(y), canvasW, canvasH}, screens, primary) != 1 {
		t.Fatal("the model no longer shows the reported failure of the fixed-size canvas")
	}
}

func TestCandidateSurfaceMaskLifecycle(t *testing.T) {
	var m candidateSurfaceMask
	small := candidateBounds{X: 897, Y: 1056, W: 360, H: 90}
	big := candidateBounds{X: 100, Y: 100, W: 1400, H: 560}
	moved := candidateBounds{X: 220, Y: 140, W: 1400, H: 560}

	// Hide masks the layer so stale pixels cannot flash on the next show.
	if !m.beginHide() || !m.masked {
		t.Fatal("beginHide did not mask")
	}

	// First letter after Hide with canvas growth (bottom-right -> middle):
	// must mask and refuse to reveal on an old-size or empty frame.
	if !m.prepareShowOrResize(false, small, big) {
		t.Fatal("showing from hidden must mask")
	}
	if m.revealForFrame(false, true, 1400, 560) {
		t.Fatal("revealed while hidden")
	}
	if m.revealForFrame(true, false, 1400, 560) {
		t.Fatal("revealed on an empty frame")
	}
	if m.revealForFrame(true, true, 360, 90) {
		t.Fatal("revealed on an old-size frame (would stretch)")
	}
	if !m.revealForFrame(true, true, 1400, 560) || m.masked {
		t.Fatal("did not reveal on target-size frame")
	}
	if m.revealForFrame(true, true, 1400, 560) {
		t.Fatal("revealed twice")
	}

	// Moving an already-visible window at the same canvas size must not blink.
	if m.prepareShowOrResize(true, big, moved) || m.masked {
		t.Fatal("moving without resizing masked the visible window")
	}

	// Resizing a visible window (e.g. caret retry or panel growth near an edge)
	// must mask until a frame builds at the actual size macOS gave.
	if !m.prepareShowOrResize(true, small, big) || !m.masked {
		t.Fatal("resizing a visible window did not mask")
	}
	m.syncActualSize(1024, 560)
	if m.revealForFrame(true, true, 1400, 560) {
		t.Fatal("revealed at requested size instead of OS-constrained actual size")
	}
	if !m.revealForFrame(true, true, 1024, 560) || m.masked {
		t.Fatal("did not reveal at OS-constrained actual size")
	}

	// Same-size Hide -> Show still masks until the new composition paints.
	m.beginHide()
	if !m.prepareShowOrResize(false, big, moved) || !m.masked {
		t.Fatal("same-size re-show did not mask stale previous composition")
	}
	if !m.revealForFrame(true, true, 1400, 560) || m.masked {
		t.Fatal("same-size re-show did not reveal on fresh frame")
	}
}
