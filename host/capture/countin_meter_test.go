package capture

import (
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

// A count-in in any meter the language allows fits: 6/8 for 8 bars, 12/8 for
// 3 bars and 5/4 for 7 bars once indexed past 32 clicks (#358 review), and the
// largest, 32 beats for 8 bars, is 256 clicks.
func TestCountInFitsEveryMeter(t *testing.T) {
	for _, c := range []struct {
		beats, unit int64
		bars, want  int
	}{
		{6, 8, 8, 48}, {12, 8, 3, 36}, {5, 4, 7, 35}, {3, 4, 8, 24}, {32, 4, 8, 256},
	} {
		m, err := seq.NewMeterMap([]seq.MeterChange{{Meter: seq.Meter{Beats: c.beats, Unit: c.unit}}})
		if err != nil {
			t.Fatal(err)
		}
		count, err := NewCountIn(m, 48000, 120000, c.bars)
		if err != nil || count.count != c.want || count.perBar != int(c.beats) {
			t.Fatalf("%d/%d for %d bars: %d clicks, %v", c.beats, c.unit, c.bars, count.count, err)
		}
		// The last click sits one beat before the count-in ends.
		beat := m.BeatTicks(0)
		clock, _ := seq.NewClock(48000, 120000)
		if last := count.beats[c.want-1]; last != clock.SampleAtTick(int64(c.want-1)*beat) || count.Frames != clock.SampleAtTick(int64(c.want)*beat) {
			t.Fatalf("%d/%d: last click %d, end %d", c.beats, c.unit, last, count.Frames)
		}
		out := [][]float32{make([]float32, count.Frames), make([]float32, count.Frames)}
		count.click(out, 0, int(count.Frames))
	}
}

// countInRebuildBlock renders exported clicks into one block the way a
// consumer at setup would: the pulse is clipped to Frames frames and to the
// block, with the sign alternating from the click's first frame.
func countInRebuildBlock(output [][]float32, cursor int64, clicks []Click) {
	frames := int64(len(output[0]))
	for _, click := range clicks {
		for offset := 0; offset < click.Frames; offset++ {
			i := click.Frame + int64(offset) - cursor
			if i < 0 || i >= frames {
				continue
			}
			level := click.Amplitude
			if offset&1 != 0 {
				level = -level
			}
			for _, ch := range output {
				ch[i] = level
			}
		}
	}
}

// Clicks must be an exact copy of the native schedule: rebuilding samples
// from the exported frame, amplitude and pulse length, in quanta that split
// pulses and end in a final partial quantum, gives the native click samples.
func TestCountInClicksRebuildNativeSamples(t *testing.T) {
	mustMeter := func(changes ...seq.MeterChange) seq.MeterMap {
		t.Helper()
		m, err := seq.NewMeterMap(changes)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	meter := func(beats, unit int64) seq.MeterMap {
		return mustMeter(seq.MeterChange{Meter: seq.Meter{Beats: beats, Unit: unit}})
	}
	// A change at the count-in's last bar line and one inside it. Inside, the
	// exported copy must still match the native schedule click for click.
	changing := mustMeter(
		seq.MeterChange{Meter: seq.Meter{Beats: 4, Unit: 4}},
		seq.MeterChange{Bar: 2, Meter: seq.Meter{Beats: 3, Unit: 4}},
	)
	type case_ struct {
		name  string
		meter seq.MeterMap
		bars  int
		rate  int
		bpm   int64
		exact bool // frames derived from the clock, not only from the schedule
	}
	var cases []case_
	add := func(name string, m seq.MeterMap, bars, rate int, bpm int64, exact bool) {
		cases = append(cases, case_{name, m, bars, rate, bpm, exact})
	}
	for bars := 0; bars <= 8; bars++ {
		add("3/4 sweep", meter(3, 4), bars, 48000, 120000, true)
	}
	for _, rate := range []int{44100, 48000, 96000} {
		add("3/4", meter(3, 4), 1, rate, 120000, true)
		add("3/4", meter(3, 4), 8, rate, 120000, true)
		add("6/8", meter(6, 8), 0, rate, 120000, true)
		add("6/8", meter(6, 8), 1, rate, 120000, true)
		add("6/8", meter(6, 8), 8, rate, 120000, true)
		add("4/4", seq.MeterMap{}, 2, rate, 120000, true)
		add("changing at end", changing, 2, rate, 120000, true)
		add("changing inside", changing, 3, rate, 120000, false)
	}
	add("3/4 fractional tempo", meter(3, 4), 2, 44100, 137333, true)
	add("6/8 fractional tempo", meter(6, 8), 3, 96000, 97123, true)

	quanta := []int{128, 129, 1024}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			count, err := NewCountIn(tc.meter, tc.rate, tc.bpm, tc.bars)
			if err != nil {
				t.Fatal(err)
			}
			clicks := count.Clicks()
			if len(clicks) != count.count {
				t.Fatalf("Clicks() has %d clicks, schedule has %d", len(clicks), count.count)
			}
			clock, err := seq.NewClock(tc.rate, tc.bpm)
			if err != nil {
				t.Fatal(err)
			}
			perBar := int(tc.meter.BeatsInBar(0))
			for beat, click := range clicks {
				if click.Frame != count.beats[beat] {
					t.Fatalf("click %d frame = %d, native schedule %d", beat, click.Frame, count.beats[beat])
				}
				if tc.exact {
					if want := clock.SampleAtTick(int64(beat) * tc.meter.BeatTicks(0)); click.Frame != want {
						t.Fatalf("click %d frame = %d, clock %d", beat, click.Frame, want)
					}
				}
				wantAmp := float32(0.12)
				if beat%perBar == 0 {
					wantAmp = 0.2
				}
				if click.Amplitude != wantAmp || click.Frames != 32 {
					t.Fatalf("click %d = amplitude %v, %d frames; want %v, 32", beat, click.Amplitude, click.Frames, wantAmp)
				}
			}
			if tc.exact && count.Frames != clock.SampleAtTick(tc.meter.BarStart(int64(tc.bars))) {
				t.Fatalf("count-in ends at %d, clock at bar start %d", count.Frames, clock.SampleAtTick(tc.meter.BarStart(int64(tc.bars))))
			}

			total := int(count.Frames)
			native := [][]float32{make([]float32, total), make([]float32, total)}
			rebuilt := [][]float32{make([]float32, total), make([]float32, total)}
			quantum := quanta[i%len(quanta)]
			for start := 0; start < total; start += quantum {
				end := min(total, start+quantum)
				nativeBlock := [][]float32{native[0][start:end], native[1][start:end]}
				count.click(nativeBlock, int64(start), end-start)
				rebuiltBlock := [][]float32{rebuilt[0][start:end], rebuilt[1][start:end]}
				countInRebuildBlock(rebuiltBlock, int64(start), clicks)
			}
			for ch := range native {
				for i := range native[ch] {
					if rebuilt[ch][i] != native[ch][i] {
						t.Fatalf("channel %d frame %d: rebuilt %v, native %v", ch, i, rebuilt[ch][i], native[ch][i])
					}
				}
			}
		})
	}
}

func TestCountInClicksAreACopy(t *testing.T) {
	count, err := NewCountIn(seq.MeterMap{}, 48000, 120000, 1)
	if err != nil {
		t.Fatal(err)
	}
	clicks := count.Clicks()
	want := []Click{
		{Frame: 0, Amplitude: 0.2, Frames: 32},
		{Frame: 24000, Amplitude: 0.12, Frames: 32},
		{Frame: 48000, Amplitude: 0.12, Frames: 32},
		{Frame: 72000, Amplitude: 0.12, Frames: 32},
	}
	for i := range want {
		if clicks[i] != want[i] {
			t.Fatalf("click %d = %+v, want %+v", i, clicks[i], want[i])
		}
	}
	// Mutating the copy must not reach the native schedule or later copies.
	clicks[0].Frame, clicks[0].Amplitude, clicks[0].Frames = -1, -1, -1
	if again := count.Clicks(); again[0] != want[0] || count.beats[0] != 0 {
		t.Fatalf("mutated copy leaked: %+v, first beat %d", again[0], count.beats[0])
	}
	if got := (CountIn{}).Clicks(); len(got) != 0 {
		t.Fatalf("zero CountIn clicks = %+v", got)
	}
}
