package project

import (
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
)

type tappedEvent struct {
	track uint8
	event seq.Event
}

// playFeelSource renders the score through the engine and returns every note
// event the scheduler produced.
func playFeelSource(t *testing.T, source string, block, frames int) []tappedEvent {
	t.Helper()
	p, diagnostics := feelProject(t, source)
	if p == nil {
		t.Fatalf("project: %+v", diagnostics)
	}
	cfg, err := CompileEngine(p, 48000, block)
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out []tappedEvent
	e.SetNoteTap(func(track uint8, event seq.Event) { out = append(out, tappedEvent{track, event}) })
	if !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff}) {
		t.Fatal("play rejected")
	}
	left, right := make([]float32, block), make([]float32, block)
	var message cmd.Message
	for at := 0; at < frames; at += block {
		e.Render(left, right)
		for e.Poll(&message) {
			if message.Kind == cmd.Fault {
				t.Fatalf("engine fault %d at frame %d", message.A, at)
			}
		}
	}
	return out
}

// At 90 BPM and 48 kHz one tick is 2000/3 samples, so each onset is checked
// as a sample, not as a tick.
func TestFeelOnsetsAreSampleExact(t *testing.T) {
	events := playFeelSource(t, feelExample(t), 128, 48000*3)
	var bd, sd, oddHat, bass int64 = -1, -1, -1, -1
	for _, tapped := range events {
		event := tapped.event
		if event.Kind != seq.NoteOn {
			continue
		}
		switch {
		case tapped.track == 0 && event.Note == uint8(drum.BD) && bd < 0:
			bd = event.Sample
		case tapped.track == 0 && event.Note == uint8(drum.SD) && sd < 0:
			sd = event.Sample
		case tapped.track == 0 && event.Note == uint8(drum.CH) && event.StepIndex == 1 && oddHat < 0:
			oddHat = event.Sample
		case tapped.track == 1 && event.Tick == 1920 && bass < 0:
			bass = event.Sample
		}
	}
	for name, got := range map[string][2]int64{"bd": {bd, 300}, "sd": {sd, 32700}, "odd ch": {oddHat, 12134}, "bass": {bass, 64000}} {
		if got[0] != got[1] {
			t.Errorf("%s onset at sample %d, want %d", name, got[0], got[1])
		}
	}
}

// A slide into the next pattern carries across the switch when the pattern
// that holds the note is nudged, in both directions.
func TestSlideAcrossPatternSwitchWithFeel(t *testing.T) {
	const source = "cicada 2\ntempo 120\nkey a minor\ntrack bass acid {}\npattern one {\n nudge = 40ticks\n swing = 66%\n gate = 50%\n 1 . 3 . 5 . 1 . 3 . 5 . 1 3 5 1~\n}\npattern two {\n 5 . 3 . 1 . 5 . 1 . 3 . 5 . 1 1~\n}\nscene a { bass = one }\nscene b { bass = two }\nsong { a b a }\n"
	var reference []tappedEvent
	for _, block := range []int{1, 128} {
		events := playFeelSource(t, source, block, 48000*6)
		slideAt := map[int64]bool{}
		for _, tapped := range events {
			if tapped.event.Kind == seq.NoteOn && tapped.event.Slide {
				slideAt[tapped.event.Tick] = true
			}
		}
		// Scene a ends at tick 3840, b at 7680. The note after each switch
		// glides from the held one; the nudge puts a's first note 40 ticks late.
		for _, tick := range []int64{3840, 7680 + 40} {
			if !slideAt[tick] {
				t.Errorf("block %d: no sliding note-on at tick %d; slides at %v", block, tick, slideAt)
			}
		}
		if reference == nil {
			reference = events
		} else if len(reference) != len(events) {
			t.Errorf("block %d changed the event count: %d against %d", block, len(events), len(reference))
		} else {
			for i := range events {
				a, b := reference[i].event, events[i].event
				a.Offset, b.Offset = 0, 0
				if a != b {
					t.Fatalf("block %d: event %d differs: %+v against %+v", block, i, a, b)
				}
			}
		}
	}
}
