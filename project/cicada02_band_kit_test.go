package project

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/graph"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/modeledkit"
)

// bandLibrary02 is the shared `band` library every cue imports: a kit built
// from modeled pieces, a grace-snare kit, tuned tom voices built on the
// shared formant function, and separate crowd_stand / crowd_shout buses
// built on crowd_formant.
const bandLibrary02 = `
instrument crowd_stand {
  param vowel = 0.25
  param spread = 0.3
  voice mono {
    out = crowd_formant(noise() * env(gate, 80ms), vowel, spread) * velocity * 0.4
  }
}
instrument crowd_shout {
  param vowel = 0.8
  param spread = 0.3
  voice mono {
    out = crowd_formant(noise() * env(gate, 80ms), vowel, spread) * velocity * 0.5
  }
}
instrument brass_lead {
  param bright = 0.6
  voice mono {
    out = brass_edge(saw(pitch), pressure, bright) * env(gate, 90ms) * velocity * 0.4
  }
}
instrument tom_voice {
  param formant_freq = 180hz
  voice mono {
    out = formant(sine(pitch), formant_freq, 0.45) * env(gate, 120ms) * velocity * 0.5
  }
}
kit band_kit {
  bd = model.kick; sd = model.snare; lt = model.tom_low; mt = model.tom_mid; ht = model.tom_high;
  ch = model.hat_closed; oh = model.hat_open; cy = model.crash;
}
kit grace_kit {
  sd = model.snare_grace; ch = model.crowd_stand; oh = model.crowd_shout;
}
pattern beat drums steps=16 {
  bd: x... .... x... ....
  sd: .... x... .... x...
  lt: x... .... .... ....
  mt: .... x... .... ....
  ht: .... .... x... ....
  ch: x.x. x.x. x.x. x.x.
}
pattern riff notes { c4 . e4 . g4 . e4 . }
`

func band02Cue(ltHz, mtHz, htHz float64) string {
	return fmt.Sprintf(`
import "demo/band"
track drums band.band_kit { lt_tune = %v mt_tune = %v ht_tune = %v }
track grace band.grace_kit {}
track stand band.crowd_stand {}
track shout band.crowd_shout {}
track brass band.brass_lead {}
track tom band.tom_voice { formant_freq = %ghz }
scene main { drums = band.beat grace = band.beat stand = band.riff shout = band.riff brass = band.riff tom = band.riff }
song { main }
`, ltHz/modeledkit.BaseFreq(modeledkit.TomLow), mtHz/modeledkit.BaseFreq(modeledkit.TomMid), htHz/modeledkit.BaseFreq(modeledkit.TomHigh), mtHz)
}

func TestCICADA02BandKitEightSharedCues(t *testing.T) {
	// Eight cues over one shared band library: each retunes the three toms
	// in Hz and re-voices the tom formant, then must load, compile to an
	// engine, and keep tom tuning monotonic in Hz.
	cues := [][3]float64{
		{82, 140, 210},
		{90, 150, 220},
		{70, 120, 180},
		{98, 139, 196},
		{110, 165, 240},
		{60, 100, 150},
		{120, 180, 260},
		{85, 145, 205},
	}
	for i, cue := range cues {
		t.Run(fmt.Sprintf("cue%d", i+1), func(t *testing.T) {
			root, _ := libraryFixture(t)
			installLibrary(t, filepath.Join(root, "lib"), "demo/band", bandLibrary02)
			libraryWrite(t, root, "main.cicada", band02Cue(cue[0], cue[1], cue[2]))
			pinLibraryFixture(t, root)
			score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
			if err != nil || score == nil || len(ds) != 0 {
				t.Fatalf("shared band library cue %d load: %v %+v", i+1, err, ds)
			}
			p, ds := FromScore(score)
			if p == nil || len(ds) != 0 {
				t.Fatalf("cue %d compile: %+v", i+1, ds)
			}
			cfg, err := CompileEngine(p, 48_000, 128)
			if err != nil {
				t.Fatalf("cue %d engine compile: %v", i+1, err)
			}
			if _, err := engine.New(cfg); err != nil {
				t.Fatalf("cue %d engine load: %v", i+1, err)
			}
			// Track order follows the main score: drums, grace, stand,
			// shout, brass, tom.
			kits := cfg.Track[0].Kit
			if kits == nil {
				t.Fatalf("cue %d: drums track has no kit", i+1)
			}
			for lane, want := range map[drum.Lane]modeledkit.Profile{
				drum.BD: modeledkit.Kick, drum.SD: modeledkit.Snare,
				drum.LT: modeledkit.TomLow, drum.MT: modeledkit.TomMid, drum.HT: modeledkit.TomHigh,
				drum.CH: modeledkit.HatClosed, drum.OH: modeledkit.HatOpen, drum.CY: modeledkit.Crash,
			} {
				b := kits[lane]
				if b.Kind != engine.KitLaneModeled || b.Model != want {
					t.Fatalf("cue %d lane %s = %+v, want modeled %s", i+1, drum.Names[lane], b, modeledkit.Names[want])
				}
			}
			// Hz tuning landed as Tune*baseFreq and rises monotonically across lt < mt < ht.
			lt := kits[drum.LT].ModelParams.Tune * modeledkit.BaseFreq(kits[drum.LT].Model)
			mt := kits[drum.MT].ModelParams.Tune * modeledkit.BaseFreq(kits[drum.MT].Model)
			ht := kits[drum.HT].ModelParams.Tune * modeledkit.BaseFreq(kits[drum.HT].Model)
			for lane, hz := range map[drum.Lane]float64{drum.LT: cue[0], drum.MT: cue[1], drum.HT: cue[2]} {
				want := hz / modeledkit.BaseFreq(kits[lane].Model)
				if got := kits[lane].ModelParams.Tune; math.Abs(got-want) > 1e-9 {
					t.Fatalf("cue %d lane %s tune_hz: got tune %v, want %v (%ghz)", i+1, drum.Names[lane], got, want, hz)
				}
			}
			if !(lt < mt && mt < ht) {
				t.Fatalf("cue %d tom tuning not monotonic in Hz: lt=%v mt=%v ht=%v", i+1, lt, mt, ht)
			}
			// The grace kit resolves its band model names onto profiles.
			grace := cfg.Track[1].Kit
			if grace == nil || grace[drum.SD].Kind != engine.KitLaneModeled || grace[drum.SD].Model != modeledkit.Snare ||
				grace[drum.SD].ModelParams != modeledkit.GraceSnareParams() {
				t.Fatalf("cue %d grace kit snare: %+v", i+1, grace)
			}
			if grace[drum.CH].Model != modeledkit.HatOpen || grace[drum.OH].Model != modeledkit.HatOpen ||
				grace[drum.CH].ModelParams.Tune >= grace[drum.OH].ModelParams.Tune {
				t.Fatalf("cue %d crowd lanes: stand=%+v shout=%+v", i+1, grace[drum.CH], grace[drum.OH])
			}
		})
	}
}

func TestCICADA02SharedGraphFunctionsLowerToCoreOps(t *testing.T) {
	decls := map[string]string{
		"formant":       "instrument ftest { voice mono { out = formant(saw(pitch), 900hz, 0.4) * env(gate, 90ms) * velocity } }",
		"crowd_formant": "instrument ctest { voice mono { out = crowd_formant(noise(), 0.3, 0.35) * env(gate, 90ms) * velocity } }",
		"brass_edge":    "instrument btest { voice mono { out = brass_edge(saw(pitch), pressure, 0.6) * env(gate, 90ms) * velocity } }",
	}
	coreOps := map[graph.Op]bool{
		graph.SampleRate: true, graph.Add: true, graph.Subtract: true, graph.Multiply: true, graph.Divide: true, graph.Saw: true, graph.Noise: true,
		graph.Envelope: true, graph.Velocity: true, graph.Gate: true, graph.Pitch: true,
		graph.Constant: true, graph.Highpass: true, graph.Lowpass: true, graph.SVF: true,
		graph.Mix: true, graph.Tanh: true, graph.Pressure: true,
	}
	for name, src := range decls {
		t.Run(name, func(t *testing.T) {
			// Signature validation: exact arities and types only.
			info, ok := instrument.SharedFunctionSignature(name)
			if !ok || info.Result != instrument.Audio {
				t.Fatalf("signature for %s: %+v %v", name, info, ok)
			}
			if err := instrument.ValidateSharedFunction(name, info.Args); err != nil {
				t.Fatalf("valid %s call rejected: %v", name, err)
			}
			if err := instrument.ValidateSharedFunction(name, info.Args[:len(info.Args)-1]); err == nil {
				t.Fatalf("%s accepted a short argument list", name)
			}
			bad := append([]instrument.Type(nil), info.Args...)
			bad[len(bad)-1] = instrument.Gate
			if err := instrument.ValidateSharedFunction(name, bad); err == nil {
				t.Fatalf("%s accepted a gate argument where %s belongs", name, info.Args[len(bad)-1])
			}
			if err := instrument.ValidateSharedFunction(name+"_bogus", info.Args); err == nil {
				t.Fatalf("%s_bogus accepted as a shared function", name)
			}
			var found bool
			for _, sig := range instrument.SharedFunctionSignatures() {
				if sig.Name == name {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s missing from SharedFunctionSignatures", name)
			}

			decl, err := instrument.ParseDeclaration(src)
			if err != nil {
				t.Fatalf("%s declaration: %v", name, err)
			}
			program, ds := instrument.Compile(decl)
			if program == nil || len(ds) != 0 {
				t.Fatalf("%s compile: %+v", name, ds)
			}
			lowered, err := instrument.Lower(program, nil)
			if err != nil {
				t.Fatalf("%s lower: %v", name, err)
			}
			// Inlined: every lowered node is a pre-existing core op and
			// none is named after the shared function itself.
			for i := 0; i < int(lowered.Len); i++ {
				op := lowered.Nodes[i].Op
				if !coreOps[op] {
					t.Fatalf("%s lowered to non-core op %v at node %d", name, op, i)
				}
			}
			// Renders through a native graph voice with finite, audible
			// output.
			voice, err := graph.NewVoice(lowered, 48_000)
			if err != nil {
				t.Fatalf("%s graph voice: %v", name, err)
			}
			voice.NoteOn(60, 127, false)
			energy := 0.0
			for i := 0; i < 4800; i++ {
				s := float64(voice.Next())
				if math.IsNaN(s) || math.IsInf(s, 0) {
					t.Fatalf("%s rendered non-finite sample %d", name, i)
				}
				energy += s * s
			}
			if energy <= 0 {
				t.Fatalf("%s graph voice rendered silence", name)
			}
		})
	}

	// Bad arities and bad types in source are compile errors, not panics.
	for name, src := range map[string]string{
		"formant arity":       "instrument badf { voice mono { out = formant(saw(pitch), 900hz) * env(gate, 90ms) } }",
		"formant type":        "instrument badf { voice mono { out = formant(saw(pitch), 0.4, 900hz) * env(gate, 90ms) } }",
		"crowd_formant arity": "instrument badc { voice mono { out = crowd_formant(noise(), 0.3) * env(gate, 90ms) } }",
		"brass_edge type":     "instrument badb { voice mono { out = brass_edge(saw(pitch), 900hz, 0.6) * env(gate, 90ms) } }",
	} {
		t.Run(name, func(t *testing.T) {
			decl, err := instrument.ParseDeclaration(src)
			if err == nil {
				_, ds := instrument.Compile(decl)
				if len(ds) == 0 {
					t.Fatalf("%s source compiled cleanly", name)
				}
				if !strings.Contains(ds[0].Message, "formant") && !strings.Contains(ds[0].Message, "brass_edge") && !strings.Contains(ds[0].Message, "hz") {
					t.Fatalf("%s diagnostic does not name the fault: %+v", name, ds)
				}
				return
			}
			if !strings.Contains(err.Error(), "line") {
				t.Fatalf("%s error is not a located parse/compile error: %v", name, err)
			}
		})
	}
}

func TestCICADA02UnknownModelRejectedAndDeclaredInstrumentPreferred(t *testing.T) {
	kit := Kit{ID: "band.bad", Lanes: map[string]string{"sd": "model.bogus"}}
	if _, err := CompileKit(kit, nil); err == nil || !strings.Contains(err.Error(), "model.bogus") {
		t.Fatalf("model.bogus must be rejected naming the unknown model, got %v", err)
	}
	// Through a whole score the same name fails engine compilation.
	bad := Kit{ID: "band.bad2", Lanes: map[string]string{"sd": "model.snare", "lt": "model.tom_low", "ch": "model.nope"}}
	if _, err := CompileKit(bad, nil); err == nil || !strings.Contains(err.Error(), "model.nope") {
		t.Fatalf("model.nope must be rejected naming the unknown model, got %v", err)
	}
	// Known band names resolve: snare, tom_low, tom_mid, tom_high.
	good := Kit{ID: "band.good", Lanes: map[string]string{
		"sd": "model.snare", "lt": "model.tom_low", "mt": "model.tom_mid", "ht": "model.tom_high",
	}}
	bindings, err := CompileKit(good, nil)
	if err != nil {
		t.Fatalf("known modeled names rejected: %v", err)
	}
	for lane, want := range map[drum.Lane]modeledkit.Profile{
		drum.SD: modeledkit.Snare, drum.LT: modeledkit.TomLow, drum.MT: modeledkit.TomMid, drum.HT: modeledkit.TomHigh,
	} {
		if bindings[lane].Kind != engine.KitLaneModeled || bindings[lane].Model != want {
			t.Fatalf("lane %s = %+v, want modeled %s", drum.Names[lane], bindings[lane], modeledkit.Names[want])
		}
	}
	// A declared instrument under a model.* name is preferred over the
	// modeled profile of the same name.
	decl, err := instrument.ParseDeclaration("instrument shells { voice mono { out = sine(pitch) * env(gate, 90ms) * velocity } }")
	if err != nil {
		t.Fatal(err)
	}
	program, ds := instrument.Compile(decl)
	if program == nil || len(ds) != 0 {
		t.Fatalf("declared instrument compile: %+v", ds)
	}
	preferred := Kit{ID: "band.pref", Lanes: map[string]string{"sd": "model.snare"}}
	bindings, err = CompileKit(preferred, map[string]*instrument.Program{"model.snare": program})
	if err != nil {
		t.Fatalf("declared model.snare instrument rejected: %v", err)
	}
	if bindings[drum.SD].Kind != engine.KitLaneGraph {
		t.Fatalf("declared instrument must be preferred over modeled snare, got %+v", bindings[drum.SD])
	}
}

func TestCICADA02ModeledkitGraceTomsAndCrowd(t *testing.T) {
	render := func(v *modeledkit.Voice, n int) []float32 {
		out := make([]float32, n)
		for i := range out {
			out[i] = v.Next()
		}
		return out
	}
	energy := func(xs []float32) float64 {
		e := 0.0
		for _, x := range xs {
			e += float64(x) * float64(x)
		}
		return e
	}

	// Grace + main independence: a grace struck at once, then a main snare
	// Hit within the same millisecond, must leave the grace ringing long
	// after the 1 ms old-strike fade is gone.
	graceOnly, err := modeledkit.NewVoice(modeledkit.Snare, 48_000, 7)
	if err != nil {
		t.Fatal(err)
	}
	graceOnly.TriggerGrace(.9)
	render(graceOnly, 480) // 10 ms in

	both, err := modeledkit.NewVoice(modeledkit.Snare, 48_000, 7)
	if err != nil {
		t.Fatal(err)
	}
	both.TriggerGrace(.9)
	both.Hit(127) // main strike immediately after the grace, < 1 ms later
	render(both, 480)
	if !both.Active() {
		t.Fatal("grace+main voice went silent while grace should still ring")
	}
	graceTail := energy(render(graceOnly, 4800))

	mainOnly, err := modeledkit.NewVoice(modeledkit.Snare, 48_000, 7)
	if err != nil {
		t.Fatal(err)
	}
	mainOnly.Hit(127)
	render(mainOnly, 480)
	mainTail := energy(render(mainOnly, 4800))
	bothTail := energy(render(both, 4800))

	if graceTail <= 0 {
		t.Fatal("grace strike rendered silence")
	}
	if bothTail <= mainTail {
		t.Fatalf("main hit truncated the grace strike: both tail %v <= main-only tail %v (grace-only tail %v)", bothTail, mainTail, graceTail)
	}
	// Reproducibility: the same seed and trigger order renders identically.
	again, _ := modeledkit.NewVoice(modeledkit.Snare, 48_000, 7)
	again.TriggerGrace(.9)
	again.Hit(127)
	first := render(again, 480)
	reference, _ := modeledkit.NewVoice(modeledkit.Snare, 48_000, 7)
	reference.TriggerGrace(.9)
	reference.Hit(127)
	second := render(reference, 480)
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("grace render not deterministic at sample %d: %v != %v", i, first[i], second[i])
		}
	}

	// Hz tom tuning is monotonic and clamps into the Params range.
	for _, profile := range []modeledkit.Profile{modeledkit.TomLow, modeledkit.TomMid, modeledkit.TomHigh} {
		v, err := modeledkit.NewVoice(profile, 48_000, 11)
		if err != nil {
			t.Fatal(err)
		}
		base := float32(modeledkit.BaseFreq(profile))
		prev := -1.0
		for _, mult := range []float32{.8, 1, 1.2, 1.5} {
			v.SetTomTuneHz(base * mult)
			tune := v.Params().Tune
			if tune <= prev {
				t.Fatalf("%s tune not monotonic at x%v: %v after %v", modeledkit.Names[profile], mult, tune, prev)
			}
			prev = tune
			if want := float64(mult); math.Abs(tune-want) > 1e-6 {
				t.Fatalf("%s tune at x%v hz: got %v want %v", modeledkit.Names[profile], mult, tune, want)
			}
			if math.Abs(float64(v.TomTuneHz())-float64(base*mult)) > 1 {
				t.Fatalf("%s TomTuneHz: got %v want ~%v", modeledkit.Names[profile], v.TomTuneHz(), base*mult)
			}
		}
		v.SetTomTuneHz(base * 8)
		if v.Params().Tune != 2 {
			t.Fatalf("%s hz clamp: got tune %v want 2", modeledkit.Names[profile], v.Params().Tune)
		}
		if err := v.Params().Validate(); err != nil {
			t.Fatalf("%s hz-tuned params invalid: %v", modeledkit.Names[profile], err)
		}
	}

	// Stand and shout crowd voices render audibly, finitely, and
	// differently through their formant banks.
	voices := map[string]*modeledkit.Voice{}
	renders := map[string][]float32{}
	for _, tc := range []struct {
		label string
		kind  modeledkit.CrowdKind
	}{
		{"stand", modeledkit.CrowdStand},
		{"shout", modeledkit.CrowdShout},
	} {
		v, err := modeledkit.NewCrowdVoice(tc.kind, 48_000, 23)
		if err != nil {
			t.Fatal(err)
		}
		voices[tc.label] = v
		v.Hit(127)
		samples := render(v, 8192)
		renders[tc.label] = samples
		for i, s := range samples {
			if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
				t.Fatalf("crowd_%s non-finite at %d", tc.label, i)
			}
		}
		if energy(samples) <= 0 {
			t.Fatalf("crowd_%s rendered silence", tc.label)
		}
	}
	identical := true
	for i := range renders["stand"] {
		if renders["stand"][i] != renders["shout"][i] {
			identical = false
			break
		}
	}
	if identical {
		t.Fatal("crowd_stand and crowd_shout rendered identically; formant presets must differ")
	}
	if modeledkit.CrowdFormants(modeledkit.CrowdStand) == modeledkit.CrowdFormants(modeledkit.CrowdShout) {
		t.Fatal("crowd presets must differ")
	}
}
