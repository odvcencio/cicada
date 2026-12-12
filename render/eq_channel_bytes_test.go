package render

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

// stereoEQScore has a four-band track EQ, a group bus EQ and a master EQ ahead
// of a compressor and a limiter, none of them with a channel.
const stereoEQScore = `cicada 2
title "Stereo EQ bytes"
tempo 100
key a minor
seed 4242
fx lows eq { type = highpass frequency = 60Hz q = 0.707 band2_type = peak band2_frequency = 250Hz band2_q = 1.2 band2_gain = -3dB band3_type = high_shelf band3_frequency = 9kHz band3_gain = 2dB }
fx bright eq { type = high_shelf frequency = 8kHz gain = 1.5dB }
fx gl comp { threshold = -18dB ratio = 2 }
fx tilt eq { type = low_shelf frequency = 120Hz gain = 1dB band2_type = peak band2_frequency = 3kHz band2_gain = -1dB }
fx lim limiter { ceiling = -1dBTP }
track bass acid { insert = lows level = -6dB pan = 0.4 }
track pad poly_keys { out = warm pan = -0.3 }
track beat drums {}
bus warm { insert = bright }
pattern line { a2 . a2 . c3 . e3 . }
pattern chords { a3 . . . e4 . . . }
pattern drumpat drums { bd: X... x... X... x...  sd: .... X... .... X... ch: x.x. x.x. x.x. x.x. }
scene main { bass = line pad = chords beat = drumpat }
song { main*4 }
master { insert = tilt -> gl -> lim }
`

// Scores with a lane on a stereo EQ that sits beside a dynamic EQ or a side EQ.
// The lane moves the stereo EQ and nothing else, so these render as they did
// before the engine refused live EQ controls for a lone dynamic EQ. The hashes
// come from `cicada render` built before that change (the review's binary).
const (
	laneStereoBesideDynamicScore = `cicada 2
tempo 100
key a minor
seed 4242
fx dyn eq { type = peak frequency = 150Hz q = 1 gain = -3dB dyn_thresh = -20dB dyn_range = -6dB }
fx st eq { type = peak frequency = 300Hz gain = -2dB }
track pad poly_keys { octave = 2 pan = 0.6 insert = dyn -> st }
pattern low { a1,e2,a2,c3 . . . . . . . }
scene main { pad = low }
song { main*2 }
automate st.gain {
  @1.1.1 -2dB
  @2.1.1 -6dB
}
`
	laneDynamicThenStereoScore = `cicada 2
tempo 100
key a minor
seed 4242
fx dyn eq { type = peak frequency = 150Hz q = 1 gain = -3dB dyn_thresh = -20dB dyn_range = -6dB }
fx st eq { type = peak frequency = 300Hz gain = -2dB }
track pad poly_keys { octave = 2 pan = 0.6 insert = st -> dyn }
pattern low { a1,e2,a2,c3 . . . . . . . }
scene main { pad = low }
song { main*2 }
automate st.gain {
  @1.1.1 -2dB
  @2.1.1 -6dB
}
`
	laneStereoBesideSideScore = `cicada 2
tempo 100
key a minor
seed 4242
fx sides eq { channel = side type = highpass frequency = 150Hz q = 0.5412 }
fx st eq { type = peak frequency = 300Hz gain = -2dB }
track pad poly_keys { octave = 2 pan = 0.6 insert = st -> sides }
pattern low { a1,e2,a2,c3 . . . . . . . }
scene main { pad = low }
song { main*2 }
automate st.gain {
  @1.1.1 -2dB
  @2.1.1 -6dB
}
`
)

// A score that does not write channel renders the bytes it rendered before
// the mid/side EQ existed (rule G1). The hashes were taken from `cicada
// render` built before the change: two examples that use EQ on a track, a
// group bus and the master, and the score above.
func TestEQChannelStereoBytesUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source func(t *testing.T) string
		bars   int
		sha    string
	}{
		{"examples/fx/aux-bus.cicada", fileSource("../examples/fx/aux-bus.cicada"), 0, "c31b9d1433fb3252a63e1a75bb50ae84e404ae9ed065d256811687d78932b901"},
		{"examples/songs/anywhere-you-are.cicada, 16 bars", fileSource("../examples/songs/anywhere-you-are.cicada"), 16, "c8d1ff6c2b31b887048489103682210dc3e5e62ae969d5c44b75e44f02109ef2"},
		{"lane on a stereo EQ before a dynamic EQ", func(*testing.T) string { return laneStereoBesideDynamicScore }, 0, "27be83279a5e2944a4799bbdf5a0423a15ae3e5fbccfc24a9db946f247a63346"},
		{"lane on a stereo EQ after a dynamic EQ", func(*testing.T) string { return laneDynamicThenStereoScore }, 0, "de48326075eae68e2397975fbe3dfc3702db8594cc113f1f10ffb98740aa993e"},
		{"lane on a stereo EQ before a side EQ", func(*testing.T) string { return laneStereoBesideSideScore }, 0, "3220f57ec72617d980d9dabc2fe480941d3d9348e133447a35e675e3d13a7d55"},
		{"stereo EQ on track, bus and master", func(*testing.T) string { return stereoEQScore }, 0, "cc73eb5809957d18b59d7d21cd957aff4d6c2e2a5b723986b80c6982b7f497b5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			score := parseCacheScore(t, tc.source(t), 2)
			got, _ := renderCacheBytes(t, score, Options{SampleRate: 48000, Bars: tc.bars, TailSec: 3})
			sum := sha256.Sum256(got)
			if hex.EncodeToString(sum[:]) != tc.sha {
				t.Fatalf("sha256 %s, want %s", hex.EncodeToString(sum[:]), tc.sha)
			}
		})
	}
}

func fileSource(path string) func(t *testing.T) string {
	return func(t *testing.T) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}
