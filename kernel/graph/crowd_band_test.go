package graph

import (
	"math"
	"testing"
)

func crowdTestProgram(hz, size, effort float32) Program {
	var p Program
	p.Nodes[0] = Node{Op: Constant, Value: hz}
	p.Nodes[1] = Node{Op: Constant, Value: size}
	p.Nodes[2] = Node{Op: Constant, Value: effort}
	p.Nodes[3] = Node{Op: Crowd, A: 0, B: 1, C: 2}
	p.Len = 4
	p.Output = 3
	return p
}

func bandpassTestProgram(toneHz, centerHz, q float32) Program {
	var p Program
	p.Nodes[0] = Node{Op: Constant, Value: toneHz}
	p.Nodes[1] = Node{Op: Sine, A: 0}
	p.Nodes[2] = Node{Op: Constant, Value: centerHz}
	p.Nodes[3] = Node{Op: Constant, Value: q}
	p.Nodes[4] = Node{Op: Bandpass, A: 1, B: 2, C: 3}
	p.Len = 5
	p.Output = 4
	return p
}

func renderCrowdBandProgram(t *testing.T, p Program, frames int) []float32 {
	t.Helper()
	voice, err := NewVoice(p, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	voice.NoteOn(60, 127, false)
	out := make([]float32, frames)
	for i := range out {
		out[i] = voice.Next()
		if math.IsNaN(float64(out[i])) || math.IsInf(float64(out[i]), 0) {
			t.Fatalf("non-finite sample at %d: %v", i, out[i])
		}
		if out[i] > 4 || out[i] < -4 {
			t.Fatalf("unbounded sample at %d: %v", i, out[i])
		}
	}
	return out
}

func rmsOf(samples []float32) float64 {
	var sum float64
	for _, s := range samples {
		sum += float64(s) * float64(s)
	}
	return math.Sqrt(sum / float64(len(samples)))
}

func TestBandpassSelectivity(t *testing.T) {
	center := renderCrowdBandProgram(t, bandpassTestProgram(1000, 1000, 8), 4800)
	offCenter := renderCrowdBandProgram(t, bandpassTestProgram(200, 1000, 8), 4800)
	centerRMS := rmsOf(center[2400:])
	offRMS := rmsOf(offCenter[2400:])
	if centerRMS == 0 {
		t.Fatal("bandpass at its center frequency is silent")
	}
	if centerRMS < 3*offRMS {
		t.Fatalf("bandpass not selective: center RMS %v, off-center RMS %v", centerRMS, offRMS)
	}
	// A tone through a bandpass tuned far away must be much quieter than
	// the same tone through a bandpass tuned to it.
	away := renderCrowdBandProgram(t, bandpassTestProgram(1000, 200, 8), 4800)
	if rmsOf(away[2400:]) > centerRMS/3 {
		t.Fatalf("bandpass tuned away passed too much: %v vs %v", rmsOf(away[2400:]), centerRMS)
	}
}

func TestCrowdSizeAndEffortScaling(t *testing.T) {
	frames := 9600
	full := renderCrowdBandProgram(t, crowdTestProgram(130, 1, 0.5), frames)
	quarter := renderCrowdBandProgram(t, crowdTestProgram(130, 0.25, 0.5), frames)
	none := renderCrowdBandProgram(t, crowdTestProgram(130, 0, 0.5), frames)
	if rmsOf(none) != 0 {
		t.Fatalf("size 0 crowd is not silent: RMS %v", rmsOf(none))
	}
	if rmsOf(full) <= rmsOf(quarter) {
		t.Fatalf("larger crowd not louder: full %v quarter %v", rmsOf(full), rmsOf(quarter))
	}
	quiet := renderCrowdBandProgram(t, crowdTestProgram(130, 1, 0), frames)
	loud := renderCrowdBandProgram(t, crowdTestProgram(130, 1, 1), frames)
	if rmsOf(quiet) == 0 || rmsOf(loud) <= rmsOf(quiet) {
		t.Fatalf("effort scaling wrong: effort 1 RMS %v, effort 0 RMS %v", rmsOf(loud), rmsOf(quiet))
	}
}

func TestCrowdDeterminismAndRestart(t *testing.T) {
	p := crowdTestProgram(130, 1, 0.7)
	first := renderCrowdBandProgram(t, p, 4800)
	second := renderCrowdBandProgram(t, p, 4800)
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("crowd not deterministic at %d: %v != %v", i, first[i], second[i])
		}
	}
	voice, err := NewVoice(p, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	voice.NoteOn(60, 127, false)
	for range 4800 {
		voice.Next()
	}
	voice.NoteOn(60, 127, false)
	for i := range first {
		if got := voice.Next(); got != first[i] {
			t.Fatalf("fresh NoteOn did not restart crowd cleanly at %d: %v != %v", i, got, first[i])
		}
	}
}

func TestCrowdSlideContinuesVoices(t *testing.T) {
	p := crowdTestProgram(130, 1, 0.7)
	voice, err := NewVoice(p, 48_000)
	if err != nil {
		t.Fatal(err)
	}
	voice.NoteOn(60, 127, false)
	for range 2400 {
		voice.Next()
	}
	voice.NoteOn(72, 127, true)
	slid := make([]float32, 480)
	for i := range slid {
		slid[i] = voice.Next()
	}
	plain := renderCrowdBandProgram(t, p, 2880)
	for i := range slid {
		if slid[i] != plain[2400+i] {
			t.Fatalf("slide restarted crowd voices at %d: %v != %v", i, slid[i], plain[2400+i])
		}
	}
}

func TestCrowdAndBandpassAllocationFree(t *testing.T) {
	for name, p := range map[string]Program{
		"crowd":    crowdTestProgram(130, 1, 0.5),
		"bandpass": bandpassTestProgram(1000, 1000, 8),
	} {
		voice, err := NewVoice(p, 48_000)
		if err != nil {
			t.Fatal(err)
		}
		voice.NoteOn(60, 127, false)
		if allocs := testing.AllocsPerRun(50, func() { voice.Next() }); allocs != 0 {
			t.Fatalf("%s Next allocated %.1f objects", name, allocs)
		}
	}
}
