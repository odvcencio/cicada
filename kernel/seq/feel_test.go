//go:build !tinygo

package seq

import (
	"reflect"
	"testing"
)

// oldSwingDelay is the formula swingDelayForGrid used before pattern feel.
func oldSwingDelay(p *Pattern, step int64) int64 {
	if step&1 == 0 {
		return 0
	}
	return (p.GridTicks()*int64(p.SwingPermille) + 500) / 1000
}

func TestFeelZeroMatchesSwing(t *testing.T) {
	for _, grid := range []uint16{0, 120, 480} {
		for _, swing := range []uint16{0, 140, 500} {
			p := Pattern{Len: 16, StepTicks: grid, SwingPermille: swing, GatePercent: 55}
			for step := int64(0); step < 64; step++ {
				if got, want := FeelDelay(&p, step), oldSwingDelay(&p, step); got != want {
					t.Fatalf("grid %d swing %d step %d: FeelDelay %d, old formula %d", grid, swing, step, got, want)
				}
				if got, want := swingDelayForGrid(&p, step), oldSwingDelay(&p, step); got != want {
					t.Fatalf("grid %d swing %d step %d: swingDelayForGrid %d, old formula %d", grid, swing, step, got, want)
				}
			}
		}
	}
}

func feelEvents(t *testing.T, p *Pattern, block int, endTick int64) []Event {
	t.Helper()
	c, err := NewClock(48000, 138000)
	if err != nil {
		t.Fatal(err)
	}
	end := c.SampleAtTick(endTick)
	var events []Event
	var buf [128]Event
	for start := int64(0); start < end; start += int64(block) {
		frames := block
		if start+int64(frames) > end {
			frames = int(end - start)
		}
		n, overflow := EventsWithGatesInBlock(p, c, 0, 0, start, frames, buf[:])
		if overflow {
			t.Fatal("event buffer overflow")
		}
		for _, ev := range buf[:n] {
			ev.Offset = 0
			events = append(events, ev)
		}
	}
	return events
}

func TestFeelDelayShiftsEveryEvent(t *testing.T) {
	base := testPattern(t)
	shifted := base
	SetFeel(&shifted, 12, 0)
	if err := shifted.Validate(); err != nil {
		t.Fatal(err)
	}
	const window = 32 * ticksPerBar
	want := feelEvents(t, &base, 1024, window+ticksPerBar)
	got := feelEvents(t, &shifted, 1024, window+ticksPerBar)
	var wantShifted, gotWindow []Event
	for _, ev := range want {
		if ev.Tick+12 < window {
			wantShifted = append(wantShifted, ev)
		}
	}
	for _, ev := range got {
		if ev.Tick < window {
			gotWindow = append(gotWindow, ev)
		}
	}
	if len(wantShifted) == 0 || len(wantShifted) != len(gotWindow) {
		t.Fatalf("event counts: baseline %d, shifted %d", len(wantShifted), len(gotWindow))
	}
	offs := 0
	for i := range wantShifted {
		a, b := wantShifted[i], gotWindow[i]
		if b.Tick != a.Tick+12 || b.Kind != a.Kind || b.Note != a.Note || b.StepIndex != a.StepIndex || b.RatchetIndex != a.RatchetIndex {
			t.Fatalf("event %d: baseline %+v, shifted %+v", i, a, b)
		}
		if a.Kind == NoteOff {
			offs++
		}
	}
	if offs == 0 {
		t.Fatal("no note-off events were compared")
	}
}

func TestLaneSwingReplacesPatternSwing(t *testing.T) {
	p := Pattern{Len: 16, StepTicks: 240, SwingPermille: 80, GatePercent: 55}
	SetFeel(&p, 0, 481)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for step := int64(0); step < 8; step++ {
		want := int64(0)
		if step&1 != 0 {
			want = 115
		}
		if got := FeelDelay(&p, step); got != want {
			t.Fatalf("step %d: delay %d, want %d", step, got, want)
		}
	}
}

func TestFeelBlockSizeIndependent(t *testing.T) {
	p := testPattern(t)
	SetFeel(&p, 20, 361)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	var reference []Event
	for _, block := range []int{32, 128, 1024} {
		events := feelEvents(t, &p, block, 16*ticksPerBar)
		if reference == nil {
			reference = events
		} else if !reflect.DeepEqual(reference, events) {
			t.Fatalf("block size %d changed the event log", block)
		}
	}
	if len(reference) == 0 {
		t.Fatal("no events")
	}
}

func TestFeelValidateRefusals(t *testing.T) {
	p := testPattern(t)
	SetFeel(&p, 0, 502)
	if p.Validate() == nil {
		t.Fatal("lane swing 501 permille was accepted")
	}
	// The boundary: on a 240-tick step with no swing, a delay of 239 ticks
	// stays inside its step and 240 ticks does not.
	for _, tc := range []struct {
		delay uint16
		ok    bool
	}{{239, true}, {240, false}} {
		p := Pattern{Len: 4, GatePercent: 55}
		SetFeel(&p, tc.delay, 0)
		if err := p.Validate(); (err == nil) != tc.ok {
			t.Errorf("delay %d: Validate = %v, want ok = %v", tc.delay, err, tc.ok)
		}
	}
	// Swing counts towards the delay: 75% lane swing is 120 ticks.
	for _, tc := range []struct {
		delay uint16
		ok    bool
	}{{119, true}, {120, false}} {
		p := Pattern{Len: 4, GatePercent: 55}
		SetFeel(&p, tc.delay, 501)
		if err := p.Validate(); (err == nil) != tc.ok {
			t.Errorf("delay %d with 500 permille lane swing: Validate = %v, want ok = %v", tc.delay, err, tc.ok)
		}
	}
}
