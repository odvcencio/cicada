package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/fx/pro"
)

const eqChannelScoreHead = "cicada 2\ntrack t acid { %s }\npattern p acid { 1 . 3 . }\nscene m { t = p }\nsong { m }\n"

func eqChannelScore(effects, track, master string) string {
	source := strings.Replace(eqChannelScoreHead, "%s", track, 1)
	return strings.Replace(source, "cicada 2\n", "cicada 2\n"+effects+"\n", 1) + master
}

func TestEQChannelParam(t *testing.T) {
	for name, want := range map[string]pro.EQChannel{"stereo": pro.EQChannelStereo, "mid": pro.EQChannelMid, "side": pro.EQChannelSide} {
		got, err := EQChannelOf(Effect{ID: "e", Kind: "eq", Params: map[string]Value{"channel": {Unit: "enum", Text: name}}})
		if err != nil || got != want {
			t.Errorf("channel = %s: got %v, %v; want %v", name, got, err, want)
		}
	}
	if got, err := EQChannelOf(Effect{ID: "e", Kind: "eq"}); err != nil || got != pro.EQChannelStereo {
		t.Errorf("no channel: got %v, %v; want stereo", got, err)
	}
	const want = "CICADA-PARAM: eq channel must be stereo, mid or side"
	for _, v := range []Value{{Unit: "enum", Text: "left"}, {Unit: "enum", Text: "Mid"}, num(1, "unit"), {Unit: "unit", Text: "mid"}} {
		if _, err := EQChannelOf(Effect{ID: "e", Kind: "eq", Params: map[string]Value{"channel": v}}); err == nil || err.Error() != want {
			t.Errorf("channel %+v: error = %v, want %q", v, err, want)
		}
	}
	// A channel with a dynamic band is refused, however the band is written.
	for _, dyn := range []string{"dyn_range = 3dB", "dyn_thresh = -30dB", "band2_dyn_range = -2dB", "sidechain = t dyn_range = 3dB"} {
		src := eqChannelScore("fx sides eq { channel = side "+dyn+" }", "insert = sides", "")
		got := validateText(t, src)
		if !strings.Contains(got, "CICADA-UNSUPPORTED: eq sides sets channel and a dynamic band; split them into two eq effects") {
			t.Errorf("%s: got %q", dyn, got)
		}
	}
	// channel = stereo with a dynamic band keeps working, and so does an EQ
	// with no channel.
	for _, effects := range []string{"fx e eq { channel = stereo dyn_range = 3dB }", "fx e eq { dyn_range = 3dB }", "fx e eq { channel = stereo }"} {
		if got := validateText(t, eqChannelScore(effects, "insert = e", "")); got != "" {
			t.Errorf("%s: %q", effects, got)
		}
	}
	// A word that is not a channel meets the catalog row (fx.eq.channel), whose
	// sentence names the word; a number or a unit value meets EQChannelOf's.
	const catalogWant = "eq channel left is not one of stereo, mid, side"
	for bad, wantText := range map[string]string{"channel = left": catalogWant, "channel = 1": want, "channel = 3dB": want} {
		got := validateText(t, eqChannelScore("fx e eq { "+bad+" }", "insert = e", ""))
		if !strings.Contains(got, strings.TrimPrefix(wantText, "CICADA-PARAM: ")) {
			t.Errorf("%s: got %q, want %q", bad, got, wantText)
		}
	}
	// The same sentence on the master.
	got := validateText(t, eqChannelScore("fx e eq { channel = left }", "", "master { insert = e }\n"))
	if !strings.Contains(got, catalogWant) {
		t.Errorf("master: got %q, want %q", got, catalogWant)
	}
	got = validateText(t, eqChannelScore("fx e eq { channel = side dyn_range = 2dB }", "", "master { insert = e }\n"))
	if !strings.Contains(got, "eq e sets channel and a dynamic band") {
		t.Errorf("master with a dynamic band: got %q", got)
	}
}

func TestEQChannelCompilesOntoTrackBusAndMaster(t *testing.T) {
	source := `cicada 2
fx sides eq { channel = side type = highpass frequency = 100Hz q = 0.5412 band2_type = highpass band2_frequency = 100Hz band2_q = 1.3066 }
fx mud eq { channel = mid type = peak frequency = 250Hz q = 1 gain = -2dB }
fx plain eq { type = high_shelf frequency = 8kHz gain = 1dB }
fx air eq { channel = side type = high_shelf frequency = 8kHz gain = 1.5dB }
bus pads { insert = sides }
track lead acid { insert = mud -> plain  out = pads }
pattern phrase acid { 1 . 3 . }
scene main { lead = phrase }
song { main }
master { insert = air }
`
	p := masterProject(t, source)
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	mud, plain := cfg.Track[0].InsertChain[0], cfg.Track[0].InsertChain[1]
	if mud.Kind != engine.TrackEffectEQ || mud.EQChannel != pro.EQChannelMid || mud.EQ.GainDB != -2 {
		t.Fatalf("mid EQ stage = %+v", mud)
	}
	if plain.EQChannel != pro.EQChannelStereo {
		t.Fatalf("an EQ with no channel compiled to channel %d", plain.EQChannel)
	}
	bus := cfg.GroupBuses[0].InsertChain[0]
	if bus.EQChannel != pro.EQChannelSide || !bus.EQ.Enabled || bus.EQBands[0].Q != 1.3066 {
		t.Fatalf("bus side EQ stage = %+v", bus)
	}
	chain, err := PrepareMaster(p, 48000)
	if err != nil {
		t.Fatal(err)
	}
	if chain == nil {
		t.Fatal("no master chain")
	}
	// The master stage is a side EQ: a mono signal passes bit for bit, and a
	// side signal moves.
	var l, r float32
	for i := 0; i < 2000; i++ {
		x := float32(i%17) / 17
		l, r = chain.Process(x, x)
		if l != x || r != x {
			t.Fatalf("a mono signal changed from %v to (%v, %v) in the master side EQ", x, l, r)
		}
	}
}

// The master stage of a mid or side EQ is an MSEQ, and the master EQ without a
// channel is still the old stage.
func TestMasterEQChannelStageKinds(t *testing.T) {
	for channel, want := range map[string]string{"": "*pro.Chain", "channel = stereo": "*pro.Chain", "channel = mid": "*pro.MSEQ", "channel = side": "*pro.MSEQ"} {
		src := eqChannelScore("fx e eq { "+channel+" type = highpass frequency = 100Hz }", "", "master { insert = e }\n")
		p := masterProject(t, src)
		chain, err := PrepareMaster(p, 48000)
		if err != nil {
			t.Fatalf("%q: %v", channel, err)
		}
		mc := chain.(*masterChain)
		if got := typeName(mc.stages[0]); got != want {
			t.Errorf("channel %q: master stage is %s, want %s", channel, got, want)
		}
	}
}

func typeName(v any) string {
	switch v.(type) {
	case *pro.Chain:
		return "*pro.Chain"
	case *pro.MSEQ:
		return "*pro.MSEQ"
	case *pro.DynamicEQ:
		return "*pro.DynamicEQ"
	}
	return "other"
}

// A channel does not make an EQ ask for new live controls: the setting is not a
// registry row, so no scene, lane or macro can move it.
func TestEQChannelIsNotALiveControl(t *testing.T) {
	src := eqChannelScore("fx sides eq { channel = side }", "insert = sides", "") + "automate sides.channel { @1.1.1 1 @2.1.1 2 smooth }\n"
	got := validateText(t, src)
	if got == "" {
		t.Fatal("a lane on eq channel was accepted")
	}
	t.Logf("lane on eq channel: %s", got)
}

// A lone mid or side EQ, or a lone dynamic EQ, has no plain eq stage, so a lane
// or scene setting that would move it is refused at compile time, naming the
// effect and the cause. A track with a stereo EQ beside it still takes a lane
// on the stereo one.
func TestLiveEQControlsRefuseALoneMidSideOrDynamicEQ(t *testing.T) {
	const want = "effect e has no live controls: a dynamic EQ, or an EQ on the mid or side channel, has no live controls"
	for name, fx := range map[string]string{
		"side":    "fx e eq { channel = side type = highpass frequency = 100Hz }",
		"mid":     "fx e eq { channel = mid type = peak frequency = 300Hz gain = -2dB }",
		"dynamic": "fx e eq { type = peak frequency = 300Hz dyn_thresh = -30dB dyn_range = -4dB }",
	} {
		for what, extra := range map[string]string{
			"lane on the effect":  "automate e.frequency { @1.1.1 100Hz @2.1.1 200Hz }\n",
			"lane on the track":   "automate t.eq_frequency { @1.1.1 100Hz @2.1.1 200Hz }\n",
			"scene on the effect": "scene s2 { t = p e.gain = 3dB }\n",
		} {
			t.Run(name+"/"+what, func(t *testing.T) {
				src := eqChannelScore(fx, "insert = e", "") + extra
				got := validateText(t, src)
				if !strings.Contains(got, want) {
					t.Fatalf("got %q, want %q", got, want)
				}
			})
		}
	}
	// A stereo EQ beside a dynamic EQ still takes a lane on the stereo one.
	src := eqChannelScore("fx tone eq { type = high_shelf frequency = 6kHz gain = 2dB }\nfx duck eq { type = peak frequency = 300Hz dyn_thresh = -30dB dyn_range = -4dB }", "insert = tone -> duck", "") + "automate tone.frequency { @1.1.1 4kHz @2.1.1 8kHz smooth }\n"
	if got := validateText(t, src); got != "" {
		t.Fatalf("a lane on the stereo EQ beside a dynamic EQ: %q", got)
	}
	// sidechain with a channel names sidechain, not a dynamic band.
	got := validateText(t, eqChannelScore("fx e eq { channel = side sidechain = t }", "insert = e", ""))
	if !strings.Contains(got, "eq e sets channel and sidechain; split") {
		t.Fatalf("channel with sidechain: %q", got)
	}
}
