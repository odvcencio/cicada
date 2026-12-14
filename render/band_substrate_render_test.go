package render

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"m31labs.dev/cicada/host/gamescore"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/sdk/gosxhost"
)

func TestUsesScheduledEngineForBandSubstrate(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{
			name: "plain baseline",
			src: `cicada 2
tempo 120
instrument lead {
  voice mono { out = saw(pitch) * env(gate, 200ms) }
}
track a lead {}
pattern p notes { 1 2 3 4 }
scene main { a = p }
song { main }
`,
			want: false,
		},
		{
			name: "band_section",
			src: `cicada 2
tempo 120
instrument lead {
  param band_section = 1
  voice poly { out = saw(pitch) * env(gate, 200ms) }
}
track a lead {}
pattern p notes { 1 2 3 4 }
scene main { a = p }
song { main }
`,
			want: true,
		},
		{
			name: "acoustic_mode",
			src: `cicada 2
tempo 120
instrument lead {
  param acoustic_mode = 1
  voice poly { out = saw(pitch) * env(gate, 200ms) }
}
track a lead {}
pattern p notes { 1 2 3 4 }
scene main { a = p }
song { main }
`,
			want: true,
		},
		{
			name: "band_stage",
			src: `cicada 2
tempo 120
instrument lead {
  param band_stage = 1
  voice poly { out = saw(pitch) * env(gate, 200ms) }
}
track a lead {}
pattern p notes { 1 2 3 4 }
scene main { a = p }
song { main }
`,
			want: true,
		},
		{
			name: "marching_snare",
			src: `cicada 2
tempo 120
kit battery {
  sd = model.marching_snare
}
track drums battery {}
pattern p drums { sd: x . x . }
scene main { drums = p }
song { main }
`,
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			score, diags := notation.Parse([]byte(tc.src))
			if score == nil {
				t.Fatalf("Parse failed: %+v", diags)
			}
			if got := UsesScheduledEngine(score, Options{}); got != tc.want {
				t.Fatalf("UsesScheduledEngine = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBandSubstrateEndToEndRenderAndGamescore(t *testing.T) {
	const src = `cicada 2

title "Band Substrate Integration"
tempo 120

instrument trumpet {
  octave = 4
  param bright = 3200Hz
  param band_section = 1
  param band_desks = 4
  param band_stage = 1
  voice poly {
    out = lowpass(saw(pitch), bright) * env(gate, 200ms) * velocity
  }
}

instrument bells {
  octave = 5
  param band_section = 5
  voice mono {
    out = sine(pitch) * env(gate, 400ms) * velocity
  }
}

instrument horn {
  octave = 3
  param acoustic_mode = 1
  param acoustic_release = 45
  voice poly {
    out = lowpass(saw(pitch), 1800Hz) * (1 - env(gate, 12ms)) * velocity
  }
}

kit battery {
  sd = model.marching_snare
  bd = model.marching_bass1
  lt = model.marching_quad1
  cy = model.marching_crash
}

track tpts trumpet {
  bright = 3800Hz
}

track chimes bells {}

track mello horn {}

track drums battery {}

pattern p_tpts notes {
  [1 3 5] - - -  4 - 3 -  2 - - -  1 - . . |
  velocity: 112 . . .  104 . 108 .  116 . . .  120 . . .
  pressure: 0.7 . . .  0.5 . 0.8 .  0.9 . . .  0.95 . . .
}

pattern p_chimes notes {
  1 - - -  - - - -  5 - - -  - - . . |
}

pattern p_horn notes {
  5, - - -  1 - - -  5, - - -  1 - . . |
}

pattern p_drums drums {
  bd: x . . .  x . . .  x . x .  x . . .
  sd: . . x .  . x x .  . . x .  x x x .
  lt: . . . .  . . . x  . . . .  . . . .
  cy: x . . .  . . . .  . . . .  . . . .
}

scene main {
  tpts = p_tpts
  chimes = p_chimes
  mello = p_horn
  drums = p_drums
}

song {
  main
}

live {
  land = bar
  phrase = 4bars
  state full = main
}
`
	score, diags := notation.Parse([]byte(src))
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("Parse diagnostic: %v", d)
		}
	}
	if score == nil {
		t.Fatal("Parse returned nil score")
	}
	if !UsesScheduledEngine(score, Options{}) {
		t.Fatal("expected UsesScheduledEngine to route band substrate score")
	}

	opts := Options{SampleRate: 48000, Bits: 32, Block: 128}
	var wav1, wav2 bytes.Buffer
	if _, err := WAV(score, opts, &wav1); err != nil {
		t.Fatalf("first render.WAV: %v", err)
	}
	if _, err := WAV(score, opts, &wav2); err != nil {
		t.Fatalf("second render.WAV: %v", err)
	}
	if !bytes.Equal(wav1.Bytes(), wav2.Bytes()) {
		t.Fatal("two render.WAV runs diverged on band substrate score")
	}

	pcm := extractFloat32WAVData(t, wav1.Bytes())
	if len(pcm) == 0 {
		t.Fatal("empty WAV output")
	}
	var energy float64
	for _, s := range pcm {
		if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
			t.Fatal("non-finite sample in WAV output")
		}
		energy += float64(s) * float64(s)
	}
	if energy < 0.01 {
		t.Fatalf("expected non-zero band WAV energy, got %v", energy)
	}

	p, diags := project.FromScore(score)
	for _, d := range diags {
		if d.Severity == "error" {
			t.Fatalf("project.FromScore diagnostic: %v", d)
		}
	}
	pack, err := gamescore.BuildBand(p, "", 48000, false)
	if err != nil {
		t.Fatalf("gamescore.BuildBand: %v", err)
	}
	if pack.Kernel != gosxhost.KernelBand {
		t.Fatalf("pack.Kernel = %d, want KernelBand (%d)", pack.Kernel, gosxhost.KernelBand)
	}
	if len(pack.Needs) != 0 {
		t.Fatalf("expected 0 external sample needs, got %d", len(pack.Needs))
	}
}

func extractFloat32WAVData(t *testing.T, raw []byte) []float32 {
	t.Helper()
	i := 12
	for i+8 <= len(raw) {
		id := string(raw[i : i+4])
		size := int(binary.LittleEndian.Uint32(raw[i+4:]))
		if id == "data" {
			payload := raw[i+8:]
			if size < len(payload) {
				payload = payload[:size]
			}
			out := make([]float32, len(payload)/4)
			for j := range out {
				out[j] = math.Float32frombits(binary.LittleEndian.Uint32(payload[j*4:]))
			}
			return out
		}
		i += 8 + size + size%2
	}
	t.Fatal("missing data chunk in WAV output")
	return nil
}
