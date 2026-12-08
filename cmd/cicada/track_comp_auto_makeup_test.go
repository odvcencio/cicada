package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
)

const autoMakeupScore = `cicada 2
tempo 120
fx glue comp { threshold = -20dB ratio = 4 attack = 5ms release = 80ms makeup = auto }
track bass poly_keys { octave = 4 insert = glue }
pattern hold { [1 3 5] - - - - - - - - - - - - - - - }
scene main { bass = hold }
song { main*16 }
`

func readStudioSamples(t *testing.T, p *liveplay.Player, frames int) []float32 {
	t.Helper()
	buf := make([]byte, frames*8)
	if _, err := io.ReadFull(p, buf); err != nil {
		t.Fatal(err)
	}
	out := make([]float32, frames*2)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(buf[i*4:]))
	}
	return out
}

// A compressor whose makeup is automatic: previewing the threshold, ratio,
// attack or release and ending the preview (cancel, or the socket closing)
// leaves every sample as a player that never previewed, and a preview of the
// gain is refused, because a live gain would leave a fixed makeup that nothing
// could turn back to automatic. The score and the stage never disagree.
func TestStudioPreviewOfATrackCompressorWithAutomaticMakeup(t *testing.T) {
	for _, descriptor := range paramdefs.Registry {
		if !strings.HasPrefix(descriptor.ID, "track.comp.") {
			continue
		}
		id, _ := kernel.FindParam(descriptor.ID)
		for _, exit := range []string{"cancel", "socket-teardown"} {
			t.Run(descriptor.ID+"/"+exit, func(t *testing.T) {
				score, reference := compiledPreviewRestoreScore(t, autoMakeupScore), compiledPreviewRestoreScore(t, autoMakeupScore)
				a, err := liveplay.New(score, 48_000)
				if err != nil {
					t.Fatal(err)
				}
				defer a.Close()
				b, err := liveplay.New(reference, 48_000)
				if err != nil {
					t.Fatal(err)
				}
				defer b.Close()
				if _, ok := a.CommittedValue(0, kernel.ParamTrackCompGain); ok {
					t.Fatal("automatic makeup was handed to the player as a committed number")
				}
				readStudioSamples(t, a, 48_000)
				readStudioSamples(t, b, 48_000)
				s := &studio{transport: &studioTransport{stream: a}}
				session := make(livePreviewSession)
				gesture := descriptor.Max
				if descriptor.ID == "track.comp.threshold" {
					gesture = -35
				}
				message := fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"value":%g}`, descriptor.ID, gesture)
				err = s.handleLiveMessage([]byte(message), session)
				if descriptor.ID == "track.comp.gain" {
					if err == nil || !strings.Contains(err.Error(), "makeup is automatic; write makeup = <dB> to ride it live") {
						t.Fatalf("the gain preview was not refused by name: %v", err)
					}
					if _, active := a.OverrideValue(0, id); active {
						t.Fatal("a refused preview left an override")
					}
				} else if err != nil {
					t.Fatal(err)
				}
				readStudioSamples(t, a, 48_000)
				readStudioSamples(t, b, 48_000)
				if exit == "cancel" {
					end := fmt.Sprintf(`{"type":"preview-end","entity":"track:bass","param":%q,"commit":false}`, descriptor.ID)
					if err := s.handleLiveMessage([]byte(end), session); err != nil && descriptor.ID != "track.comp.gain" {
						t.Fatal(err)
					}
				} else {
					session.close()
				}
				readStudioSamples(t, a, 9_600) // the restore lands and the 5 ms glide settles
				readStudioSamples(t, b, 9_600)
				x, y := readStudioSamples(t, a, 96_000), readStudioSamples(t, b, 96_000)
				// The smoothed controls stop a few ulps short of their targets, so
				// the match is the one the lifecycle matrix uses: the difference
				// RMS stays under 0.3% of the reference RMS. A makeup left at a
				// fixed 0 dB is 7.5 dB, 138%, off.
				var difference, energy float64
				for i := range x {
					d := float64(x[i] - y[i])
					difference += d * d
					energy += float64(y[i]) * float64(y[i])
				}
				ratio := math.Sqrt(difference / energy)
				t.Logf("difference RMS %.6f of the reference RMS", ratio)
				if ratio > .003 {
					t.Fatalf("restored audio differs from a player that never previewed: difference RMS %.4f of the reference", ratio)
				}
			})
		}
	}
}
