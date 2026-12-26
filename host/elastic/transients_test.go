package elastic

import (
	"context"
	"math"
	"slices"
	"testing"

	"m31labs.dev/cicada/internal/warp"
)

// Each click is 14 dB below a sustained bass tone. Neither the channel
// peak nor a mono sum can distinguish the attacks from the tone.
func TestAttacksOverSustainedBass(t *testing.T) {
	for _, rate := range []int{22050, 44100, 48000, 96000, 192000} {
		frames := int64(rate)
		boundary := int64(32 * (rate / 500))
		hits := []int64{boundary - 1, 3 * boundary, 6*boundary + 1, 9*boundary + 57}
		for _, clicks := range []bool{false, true} {
			read := func(_ context.Context, at int64, l, r []float32) error {
				for i := range l {
					f := at + int64(i)
					v := float32(.55 * math.Cos(2*math.Pi*41.2*float64(f)/float64(rate)))
					l[i], r[i] = v, v
					if clicks && slices.Contains(hits, f) {
						l[i] += .11
						r[i] -= .11
					}
				}
				return nil
			}
			got, err := Detect(t.Context(), rate, frames, read, 20)
			want := []int64{0}
			if clicks {
				want = append(want, hits...)
			}
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("%d Hz, clicks %t: got %v, want %v (%v)", rate, clicks, got, want, err)
			}
			if rate == 48000 && clicks {
				m, _ := warp.Parse("48000:72000", 48000)
				var positions []int64
				err = Warp(t.Context(), rate, m, read, func(_ context.Context, at int64, l, r []float32) error {
					for i, v := range l {
						// On the side channel, the shared bass cancels exactly.
						if v != r[i] {
							if math.Abs(float64(v-r[i])-.22) > 1e-6 {
								t.Fatal("smeared pulse", at, i)
							}
							positions = append(positions, at+int64(i))
						}
					}
					return nil
				})
				if err != nil || len(positions) != len(hits) {
					t.Fatal(positions, err)
				}
				for i, at := range positions {
					if at != m.Frame(hits[i]) {
						t.Fatal(i, at)
					}
				}
			}
		}
	}
}

// A decay can end abruptly inside a detector window. The peak from
// before the cut must not turn the falling edge into another attack.
func TestDetectIgnoresCutToSilence(t *testing.T) {
	for _, tail := range []float32{0, .0002} {
		read := func(_ context.Context, at int64, l, r []float32) error {
			for i := range l {
				f := at + int64(i)
				l[i], r[i] = tail, -tail
				for _, onset := range []int64{0, 10400, 24200, 34000} {
					if d := float64(f - onset); d >= 0 && d < 7100 {
						v := float32(.94 * math.Exp(-d/1870) * math.Cos(.09*d))
						l[i], r[i] = v, -v
					}
				}
			}
			return nil
		}
		got, err := Detect(t.Context(), 48000, 48000, read, 20)
		if err != nil || !slices.Equal(got, []int64{0, 10400, 24200, 34000}) {
			t.Errorf("tail %g: %v (%v)", tail, got, err)
		}
	}
}

func TestDetectRejectsInvalidInput(t *testing.T) {
	bad := func(_ context.Context, at int64, l, r []float32) error { r[0] = float32(math.NaN()); return nil }
	if _, err := Detect(t.Context(), 48000, 64, bad, 1); err == nil {
		t.Fatal("accepted invalid samples")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Detect(ctx, 48000, 64, bad, 1); err != context.Canceled {
		t.Fatal(err)
	}
}
