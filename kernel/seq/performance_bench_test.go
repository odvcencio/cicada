package seq

import "testing"

func BenchmarkDensePerformance(b *testing.B) {
	clock, _ := NewClock(48000, 123457)
	p := &Performance{LengthTicks: 16 * 4 * PPQ}
	for i := int64(0); i < 512; i++ {
		p.Notes = append(p.Notes, PerformedNote{Tick: i * 120, EndTick: i*120 + 115, Note: 60, Velocity: 96})
	}
	var block [16]Event
	b.ReportAllocs()
	offset := int64(0)
	for b.Loop() {
		if _, overflow := PerformanceEventsInBlock(p, clock, 0, 0, 0, offset, 128, 0, block[:], true); overflow {
			b.Fatal("overflow")
		}
		offset += 128
	}
}

// Check the inverse-clock bounds independently of the block size. A tempo
// change can land on a release, attack, reset and controller at once.
func TestDensePerformanceBlockEdges(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		c, _ := NewClock(rate, 111009)
		c, _ = c.Reanchor(60, 157321)
		p := &Performance{LengthTicks: 60, Notes: []PerformedNote{
			{Tick: 40, EndTick: 60, Note: 60, Velocity: 90},
			{Tick: 0, EndTick: 34, Note: 60, Velocity: 77, Expressions: []PerformedExpression{
				{Tick: 0, Params: Expression{Set: true}}, {Tick: 33, Params: Expression{Set: true}},
			}},
		}, Groups: []ControlGroup{{Name: "wind", Points: []GroupPoint{{Tick: 1}, {Tick: 59}}}}}
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
		for _, gates := range []bool{true, false} {
			end := c.SampleAtTick(180)
			start := c.AnchorSample - 3
			var all, block [48]Event
			n, overflow := PerformanceEventsInBlock(p, c, 1, 2, 0, start, int(end-start), 3, all[:], gates)
			want := 4
			if gates {
				want = 18
			}
			if overflow || n != want {
				t.Fatalf("got %d events instead of %d, overflow %v", n, want, overflow)
			}
			for _, size := range []int{1, 31, 128, 257} {
				got := 0
				for cursor := start; cursor < end; cursor += int64(size) {
					frames := min(size, int(end-cursor))
					k, full := PerformanceEventsInBlock(p, c, 1, 2, 0, cursor, frames, 3, block[:], gates)
					if full {
						t.Fatal("short block overflow")
					}
					for _, event := range block[:k] {
						if event.Offset < 0 || int(event.Offset) >= frames || event.Sample != c.SampleAtTick(event.Tick) {
							t.Fatal("outside block", event)
						}
						event.Offset += int32(cursor - start)
						if got >= n || event != all[got] {
							t.Fatalf("block %d event %d: %+v", size, got, event)
						}
						got++
					}
				}
				if got != n {
					t.Fatalf("%d frames lost events: %d of %d", size, got, n)
				}
			}
			if gates {
				if n, full := PerformanceEventsInBlock(p, c, 1, 2, 0, c.AnchorSample, 1, 3, block[:3], true); n != 3 || !full {
					t.Fatalf("anchor burst size %d, overflow %v", n, full)
				}
			}
		}
	}
}
