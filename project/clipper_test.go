package project

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

func enumValue(text string) Value { return Value{Unit: "enum", Text: text} }

func TestClipperParams(t *testing.T) {
	p, err := ClipperParamsFromValues(map[string]Value{
		"ceiling": num(-4, "db"), "shape": enumValue("soft"), "knee": num(5, "db"), "oversample": enumValue("off"), "mix": num(.5, "unit"),
	})
	if err != nil || p != (pro.ClipperParams{CeilingDB: -4, Shape: pro.ClipSoft, KneeDB: 5, Oversample: false, Mix: .5}) {
		t.Fatalf("settings not read: %+v %v", p, err)
	}
	d, err := ClipperParamsFromValues(map[string]Value{})
	if err != nil || d != (pro.ClipperParams{CeilingDB: 0, Shape: pro.ClipHard, KneeDB: 3, Oversample: true, Mix: 1}) {
		t.Fatalf("defaults wrong: %+v %v", d, err)
	}
	for _, edge := range []map[string]Value{
		{"ceiling": num(-24, "db")}, {"ceiling": num(0, "db")}, {"ceiling": num(12, "db")}, {"knee": num(0, "db")}, {"knee": num(12, "db")},
		{"mix": num(0, "unit")}, {"mix": num(1, "unit")}, {"shape": enumValue("hard")}, {"oversample": enumValue("on")},
	} {
		if _, err := ClipperParamsFromValues(edge); err != nil {
			t.Errorf("%v: %v", edge, err)
		}
	}
	number := num(1, "unit")
	for _, tc := range []struct {
		name  string
		value Value
		want  string
	}{
		{"ceiling", num(-24.5, "db"), "CICADA-PARAM: clipper ceiling must be -24 to 12 dB"},
		{"ceiling", num(12.5, "db"), "CICADA-PARAM: clipper ceiling must be -24 to 12 dB"},
		{"ceiling", num(-4, "unit"), "CICADA-PARAM: clipper ceiling requires decibels, such as -4dB"},
		{"ceiling", num(-4, "hz"), "CICADA-PARAM: clipper ceiling requires decibels, such as -4dB"},
		{"ceiling", enumValue("off"), "CICADA-PARAM: clipper ceiling requires decibels, such as -4dB"},
		{"shape", enumValue("fold"), "CICADA-PARAM: clipper shape must be hard or soft"},
		{"shape", number, "CICADA-PARAM: clipper shape must be hard or soft"},
		{"knee", num(12.5, "db"), "CICADA-PARAM: clipper knee must be 0 to 12 dB"},
		{"knee", num(-1, "db"), "CICADA-PARAM: clipper knee must be 0 to 12 dB"},
		{"knee", num(3, "ms"), "CICADA-PARAM: clipper knee requires decibels, such as 3dB"},
		{"oversample", enumValue("2x"), "CICADA-PARAM: clipper oversample must be on or off"},
		{"oversample", number, "CICADA-PARAM: clipper oversample must be on or off"},
		{"mix", num(-.1, "unit"), "CICADA-PARAM: clipper mix must be 0 to 1"},
		{"mix", num(1.1, "unit"), "CICADA-PARAM: clipper mix must be 0 to 1"},
		{"mix", num(.5, "ms"), "CICADA-PARAM: clipper mix requires a plain number from 0 to 1"},
		{"mix", enumValue("on"), "CICADA-PARAM: clipper mix requires a plain number from 0 to 1"},
		{"drive", number, "CICADA-PARAM: unknown clipper parameter drive"},
	} {
		_, err := ClipperParamsFromValues(map[string]Value{tc.name: tc.value})
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestClipperCompilesOntoTrackBusAndMaster(t *testing.T) {
	source := `cicada 2
fx peaks clipper { ceiling = -4dB }
fx grit clipper { ceiling = -2dB shape = soft knee = 4dB mix = 0.5 oversample = off }
fx mclip clipper { ceiling = -1.5dB shape = soft knee = 3dB }
fx ceiling limiter { ceiling = -1dBTP }
bus pads { insert = grit }
track lead acid { insert = peaks  out = pads }
pattern phrase acid { 1 . 3 . }
scene main { lead = phrase }
song { main }
master { insert = mclip -> ceiling }
`
	p := masterProject(t, source)
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	stage := cfg.Track[0].InsertChain[0]
	if stage.Kind != engine.TrackEffectClipper || stage.Clipper == nil || stage.Clipper.CeilingDB != -4 || !stage.Clipper.Oversample {
		t.Fatalf("track clipper stage = %+v", stage)
	}
	bus := cfg.GroupBuses[0].InsertChain[0]
	if bus.Kind != engine.TrackEffectClipper || bus.Clipper.Shape != pro.ClipSoft || bus.Clipper.Oversample || bus.Clipper.Mix != .5 {
		t.Fatalf("bus clipper stage = %+v", bus)
	}
	master, err := PrepareMaster(p, 48000)
	if err != nil || master == nil {
		t.Fatalf("PrepareMaster: %v", err)
	}
	if got := master.LatencyFrames(); got < 21 {
		t.Fatalf("the master chain reports %d frames of latency; the oversampled clipper alone is 21", got)
	}
	for _, bad := range []struct{ name, source, want string }{
		{"ceiling", "cicada 2\nfx g clipper { ceiling = 13dB }\ntrack t acid { insert = g }\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\n", "clipper ceiling must be -24 to 12 dB"},
		{"unit", "cicada 2\nfx g clipper { ceiling = -3 }\ntrack t acid { insert = g }\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\n", "clipper ceiling requires decibels, such as -4dB"},
		{"master ceiling", "cicada 2\nfx g clipper { ceiling = 13dB }\ntrack t acid {}\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\nmaster { insert = g }\n", "clipper ceiling must be -24 to 12 dB"},
		{"unknown", "cicada 2\nfx g clipper { cutoff = 1 }\ntrack t acid { insert = g }\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\n", "unknown clipper parameter cutoff"},
		{"music bus", "cicada 2\nfx g clipper {}\ntrack t acid {}\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\nbus music { insert = g }\n", "music bus insert of clipper is not implemented"},
		{"not inserted", "cicada 2\nfx g clipper {}\ntrack t acid {}\npattern p acid { 1 }\nscene m { t = p }\nsong { m }\n", "effect g must be inserted on a track, bus, or master"},
	} {
		if got := validateText(t, bad.source); !strings.Contains(got, bad.want) {
			t.Errorf("%s: got %q, want %q", bad.name, got, bad.want)
		}
	}
}

// The export gain enters ahead of a clipper that sits directly before the last
// limiter, so the clipper sees it. A clipper anywhere else leaves the rule as
// it was.
func TestMasterGainPointAheadOfClipper(t *testing.T) {
	declarations := map[string]string{
		"tone":    "fx tone eq { type = highpass frequency = 25Hz }",
		"clip":    "fx clip clipper { ceiling = -2dB }",
		"clip2":   "fx clip2 clipper { ceiling = -1dB }",
		"guard":   "fx guard limiter { ceiling = -6dBTP }",
		"ceiling": "fx ceiling limiter { ceiling = -1dBTP }",
		"stereo":  "fx stereo width { amount = 1.1 }",
	}
	for _, tc := range []struct {
		name    string
		inserts []string
		want    ExportGainPoint
		stage   int
	}{
		{"eq, clipper, limiter", []string{"tone", "clip", "ceiling"}, GainBeforeLastLimiter, 1},
		{"clipper, eq, limiter", []string{"clip", "tone", "ceiling"}, GainBeforeLastLimiter, 2},
		{"clipper, limiter: the gain joins the master level", []string{"clip", "ceiling"}, GainAtMasterInput, 0},
		{"clipper, limiter, eq", []string{"clip", "ceiling", "tone"}, GainAtMasterInput, 0},
		{"eq, limiter, clipper: after the limiter changes nothing", []string{"tone", "ceiling", "clip"}, GainBeforeLastLimiter, 1},
		{"a clipper and no limiter", []string{"tone", "clip"}, GainAfterChain, -1},
		{"two clippers: only the one next to the limiter", []string{"clip", "clip2", "ceiling"}, GainBeforeLastLimiter, 1},
		{"a guard limiter, a clipper, the last limiter", []string{"guard", "clip", "ceiling"}, GainBeforeLastLimiter, 1},
		{"eq, limiter, no clipper", []string{"tone", "ceiling"}, GainBeforeLastLimiter, 1},
		{"clipper, stereo, limiter, clipper", []string{"clip", "stereo", "ceiling", "clip2"}, GainBeforeLastLimiter, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "cicada 2\ntempo 120\ntrack a acid {}\npattern p { 1 5 1 3 }\nscene s { a = p }\nsong { s }\n"
			for _, name := range tc.inserts {
				source += declarations[name] + "\n"
			}
			source += "master { insert = " + strings.Join(tc.inserts, " -> ") + " }\n"
			p := masterProject(t, source)
			if got := MasterExportGainPoint(p); got != tc.want {
				t.Fatalf("gain point %d, want %d", got, tc.want)
			}
			if got := masterGainStage(p); got != tc.stage {
				t.Fatalf("gain stage %d, want %d", got, tc.stage)
			}
			chain, err := PrepareMaster(p, 48000)
			if err != nil {
				t.Fatal(err)
			}
			c := chain.(*masterChain)
			switch {
			case tc.stage < 0:
				if c.gainAt != len(c.stages) {
					t.Fatalf("gainAt %d, want %d", c.gainAt, len(c.stages))
				}
			case tc.stage == 0:
				if c.gainAt != -1 {
					t.Fatalf("gainAt %d, want -1", c.gainAt)
				}
			default:
				if c.gainAt != tc.stage {
					t.Fatalf("gainAt %d, want %d", c.gainAt, tc.stage)
				}
			}
		})
	}
	// The gain reaches the clipper: 6 dB more gain in front of a clipper at
	// -6 dB is cut by it, and the limiter after it sees only the clipped level.
	source := "cicada 2\ntempo 120\ntrack a acid {}\npattern p { 1 5 1 3 }\nscene s { a = p }\nsong { s }\n" +
		"fx tone eq { type = highpass frequency = 25Hz }\nfx clip clipper { ceiling = -6dB oversample = off }\nfx ceiling limiter { ceiling = -1dBTP lookahead = 1ms }\n" +
		"master { insert = tone -> clip -> ceiling }\n"
	chain, err := PrepareMaster(masterProject(t, source), 48000)
	if err != nil {
		t.Fatal(err)
	}
	if !SetMasterExportGain(chain, 2) {
		t.Fatal("the chain takes no export gain")
	}
	peak := float32(0)
	for i := 0; i < 4800; i++ {
		x := float32(0.4 * math.Sin(float64(i)*.13)) // 0.8 after the gain, over the clip level of 0.5
		l, _ := chain.Process(x, x)
		if i > 2000 && l > peak {
			peak = l
		}
	}
	if peak > 0.5012 || peak < 0.45 {
		t.Fatalf("the clipper did not see the export gain: output %v, want about 0.5", peak)
	}
}

// The master cache replays a chain from its gain point; with the gain point
// ahead of a clipper the replay must run the clipper and the limiter and give
// the bytes of a full run at the same gain.
func TestMasterChainWithClipperReplaysFromTheGainPoint(t *testing.T) {
	source := "cicada 2\ntempo 120\ntrack a acid {}\npattern p { 1 5 1 3 }\nscene s { a = p }\nsong { s }\n" +
		"fx tone eq { type = highpass frequency = 25Hz }\nfx clip clipper { ceiling = -6dB }\nfx ceiling limiter { ceiling = -1dBTP lookahead = 1ms }\n" +
		"master { insert = tone -> clip -> ceiling }\n"
	p := masterProject(t, source)
	input := make([]float32, 0, 2*9600)
	for i := 0; i < 9600; i++ {
		v := float32(0.9) * float32(i%97-48) / 48
		input = append(input, v, -v/2)
	}
	run := func(chain *masterChain, gain float32, frames []float32) []float32 {
		chain.gain = gain
		var out []float32
		for i := 0; i < len(frames); i += 2 {
			l, r := chain.Process(frames[i], frames[i+1])
			out = append(out, l, r)
		}
		return out
	}
	build := func() *masterChain {
		c, err := PrepareMaster(p, 48000)
		if err != nil {
			t.Fatal(err)
		}
		return c.(*masterChain)
	}
	tap := &GainPointTap{Mode: GainPointCapture}
	capture := build()
	if !SetMasterGainPointTap(capture, tap) {
		t.Fatal("a chain with a clipper ahead of the limiter takes no tap")
	}
	first := run(capture, 1.7, input)
	if len(tap.Frames) != len(input) {
		t.Fatalf("the tap stored %d samples of %d", len(tap.Frames), len(input))
	}
	replay := build()
	replayTap := &GainPointTap{Mode: GainPointReplay, Frames: tap.Frames}
	SetMasterGainPointTap(replay, replayTap)
	again := run(replay, 1.7, make([]float32, len(input)))
	for i := range first {
		if first[i] != again[i] {
			t.Fatalf("sample %d: capture %v, replay %v", i, first[i], again[i])
		}
	}
	// A different gain from the same stored signal equals a full run at it.
	other := build()
	full := run(other, 2.3, input)
	replayTap2 := &GainPointTap{Mode: GainPointReplay, Frames: tap.Frames}
	replay2 := build()
	SetMasterGainPointTap(replay2, replayTap2)
	got := run(replay2, 2.3, make([]float32, len(input)))
	for i := range full {
		if full[i] != got[i] {
			t.Fatalf("sample %d at gain 2.3: full run %v, replay %v", i, full[i], got[i])
		}
	}
}
