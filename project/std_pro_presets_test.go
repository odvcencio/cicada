package project

import (
	"math"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/keyboard"
)

const (
	oldStdDrumsPin     = "c7bafbb604ec8a3039ace6dd7bd6709b6e34174235b36cfabae86c7734e5ced0"
	oldStdSynthPin     = "8207d64f5a94663dd9603238b9e482545e97d4970ad0758c8d1feddaaddbaab3"
	oldStdFXPinV1      = "06ec933ba9fe6f58b3f5f4c9ff2caae1b82449ee94a3347b893ce3f4ab883b22"
	oldStdFXPinV2      = "896e38206fd1d005708666e1ad0866b7182dddea5765ad91d7249ab1461a0ecd"
	oldStdFXPinV3      = "c45d7116f4d7a3c12aa8e1ec00060d2d47de173b77e1252203d04fbb323c44ed"
	oldStdPresetsPinV1 = "ab12d7a5ac56f9164e4df9548a79b48bd0561c849d73bf26c2568ffdbd98dce6"
	oldStdPresetsPinV2 = "517b30d5760ec0318144abc2e24777f8a83e729b384e7f16b1c6d2daae2ef18c"
	oldStdPresetsPinV3 = "dbcaf8ac2712afda535f982e7047c77ef07b80b01a67c3a4c749c4d6ff9a2d81"
)

var stdProFixtureSources = map[string][]string{
	"drums": {
		`cicada 2
import "std/drums"
track kd drums.ukg-kick {}
track sn drums.ukg-snare {}
track cp drums.ukg-clap {}
track rm drums.ukg-rim {}
track ch drums.ukg-ch {}
track oh drums.ukg-oh {}
track tm drums.ukg-tom {}
track kit drums.ukg {}
pattern hit notes { c2 . c2 . }
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... cp: ....x.......x... rs: ..x...x...x...x. ch: x.x.x.x.x.x.x.x. oh: ......x.......x. lt: ............x... mt: .............x.. ht: ..............x. }
scene main { kd = hit sn = hit cp = hit rm = hit ch = hit oh = hit tm = hit kit = beat }
song { main }
`,
		`cicada 2
import "std/drums"
track kd drums.kick-808 {}
track sn drums.snare-808 {}
track cp drums.clap-808 {}
track ch drums.ch-808 {}
track oh drums.oh-808 {}
track cb drums.cb-808 {}
track lt drums.lt-808 {}
track ht drums.ht-808 {}
track kit drums.kit-808 {}
pattern hit notes { c2 . c2 . }
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... cp: ....x.......x... ch: x.x.x.x.x.x.x.x. oh: ......x.......x. cb: ..x...x...x...x. lt: ............x... ht: ..............x. }
scene main { kd = hit sn = hit cp = hit ch = hit oh = hit cb = hit lt = hit ht = hit kit = beat }
song { main }
`,
		`cicada 2
import "std/drums"
track kd drums.kick-909 {}
track sn drums.snare-909 {}
track cp drums.clap-909 {}
track ch drums.ch-909 {}
track oh drums.oh-909 {}
track rd drums.rd-909 {}
track kit909 drums.kit-909 {}
track kddnb drums.kick-dnb {}
track sndnb drums.snare-dnb {}
track chdnb drums.ch-dnb {}
track ohdnb drums.oh-dnb {}
track ghdnb drums.ghost-dnb {}
track kitdnb drums.kit-dnb {}
pattern hit notes { c2 . c2 . }
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... cp: ....x.......x... rs: ..x...x...x...x. ch: x.x.x.x.x.x.x.x. oh: ......x.......x. cy: x.......x....... }
scene main { kd = hit sn = hit cp = hit ch = hit oh = hit rd = hit kit909 = beat kddnb = hit sndnb = hit chdnb = hit ohdnb = hit ghdnb = hit kitdnb = beat }
song { main }
`,
	},
	"synth": {
		`cicada 2
import "std/synth"
track vox synth.vox-chop { cutoff = 2100Hz vowel = 0.65 decay = 220ms air = 0.2 }
track reese synth.reese-bass { cutoff = 520Hz res = 0.35 detune = 0.014 sub = 0.5 }
track sub synth.sub-808 { punch = 0.7 glide = 26ms drive = 0.4 decay = 620ms }
track pluck synth.warm-pluck { cutoff = 760Hz decay = 240ms bright = 2.8 }
track lead synth.supersaw-lead { cutoff = 4600Hz detune = 0.016 release = 200ms }
pattern notes_hi { c4 . e4 . g4 . c5 . }
pattern notes_lo { c2 . eb2 . g2 . bb2 . }
scene main { vox = notes_hi reese = notes_lo sub = notes_lo pluck = notes_hi lead = notes_hi }
song { main }
`,
	},
	"fx": {
		`cicada 2
import "std/fx"
track bass acid { insert = fx.warm-drive -> fx.sub-clean -> fx.drum-punch }
track pad piano { insert = fx.wide-chorus -> fx.track-wide }
track drums drums { insert = fx.drum-snap -> fx.drum-glue }
track lead acid { insert = fx.mud-cut -> fx.vocal-deess -> fx.vocal-presence }
pattern riff { c3 . e3 . g3 . c4 . }
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }
scene main { bass = riff pad = riff drums = beat lead = riff }
song { main }
master { insert = fx.master-clean -> fx.master-air -> fx.master-width -> fx.master-glue -> fx.master-clip -> fx.master-limiter }
`,
		`cicada 2
import "std/fx"
track lead acid { send fx.slap-delay = 0.3 send fx.plate-room = 0.25 }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
bus music { insert = fx.pump-sidechain }
`,
		`cicada 2
import "std/fx"
track lead acid { send fx.dub-delay = 0.3 send fx.lush-hall = 0.25 }
track pad acid { insert = fx.stereo-phaser -> fx.ott-glue }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff pad = riff }
song { main }
`,
		`cicada 2
import "std/fx"
track lead acid { insert = fx.warm-drive }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
master { insert = fx.ir-hall }
`,
		`cicada 2
import "std/fx"
track lead acid { insert = fx.warm-drive }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
master { insert = fx.ir-plate }
`,
		`cicada 2
import "std/fx"
track lead acid { insert = fx.warm-drive }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
master { insert = fx.ir-room }
`,
	},
	"presets": {
		`cicada 2
import "std/presets"
track drums presets.kit-ukg {}
track bells presets.glass-bell {}
track bass presets.m1-organ-bass {}
track s808 presets.sub-808 {}
track rfm presets.reese-fm {}
track slap presets.slap-fm {}
track ukgsub presets.ukg-sub {}
track rhodes presets.suitcase-rhodes {}
track wurli presets.dusty-wurli {}
track pad presets.juno-pad {}
track str presets.solina-strings {}
track stab presets.prophet-stabs {}
track brass presets.warm-brass {}
track lead presets.mono-lead {}
track vpiano presets.velvet-piano {}
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }
pattern chords notes { c4 . e4 . g4 . c5 . }
pattern riff notes { g2 . g2 . bb2 . c3 . }
scene main { drums = beat bells = chords bass = riff s808 = riff rfm = riff slap = riff ukgsub = riff rhodes = chords wurli = chords pad = chords str = chords stab = chords brass = chords lead = chords vpiano = chords }
song { main }
`,
		`cicada 2
import "std/presets"
track d909 presets.kit-909 {}
track d808 presets.kit-808 {}
track dbap presets.kit-boom-bap {}
track djungle presets.kit-jungle {}
track dneo presets.kit-neosoul {}
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... cp: ....x.......x... rs: ..x...x...x...x. ch: x.x.x.x.x.x.x.x. oh: ......x.......x. cb: ..x...x...x...x. lt: ............x... ht: ..............x. cy: x............... }
scene main { d909 = beat d808 = beat dbap = beat djungle = beat dneo = beat }
song { main }
`,
		`cicada 2
import "std/presets"
track wtreese presets.wt-reese {}
track wtlead presets.wt-formant-lead {}
track wtpad presets.wt-evolving-pad {}
track gshim presets.gran-shimmer {}
track gchoir presets.gran-choir-pad {}
pattern riff notes { c2 . eb2 . g2 . c2 . }
pattern chords notes { c4 . e4 . g4 . c5 . }
scene main { wtreese = riff wtlead = chords wtpad = chords gshim = chords gchoir = chords }
song { main }
`,
	},
}

func renderStdTestScore(t *testing.T, source string) (*Project, engine.Config, float64) {
	t.Helper()
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	root := t.TempDir()
	libraryWrite(t, root, "cicada.mod", "project std-pro\ncicada 2\nentry \"main.cicada\"\n")
	libraryWrite(t, root, "main.cicada", source)
	pinLibraryFixture(t, root)
	score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
	if err != nil || score == nil || hasErrors(ds) {
		t.Fatalf("LoadScore: err=%v ds=%+v\nsource:\n%s", err, ds, source)
	}
	p, ds := FromScore(score)
	if p == nil || hasErrors(ds) {
		t.Fatalf("FromScore: ds=%+v", ds)
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatalf("CompileEngine: %v", err)
	}
	eng, err := engine.New(cfg)
	if err != nil || !eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatalf("engine.New/Play: %v", err)
	}
	var bufL, bufR [128]float32
	energy := 0.0
	for block := 0; block < 96; block++ {
		eng.Render(bufL[:], bufR[:])
		for i := range bufL {
			l, r := float64(bufL[i]), float64(bufR[i])
			if math.IsNaN(l) || math.IsInf(l, 0) || math.IsNaN(r) || math.IsInf(r, 0) {
				t.Fatalf("non-finite sample at block=%d frame=%d: (%v, %v)", block, i, l, r)
			}
			energy += l*l + r*r
		}
	}
	if energy == 0 {
		t.Fatal("rendered stereo audio is silent")
	}
	return p, cfg, energy
}

func TestStdProFXPresetsParseValidateAndRender(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{
			name: "track-insert-chain",
			source: `cicada 2
import "std/fx"
track bass acid { insert = fx.warm-drive -> fx.sub-clean -> fx.drum-punch }
track pad piano { insert = fx.wide-chorus }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { bass = riff pad = riff }
song { main }
`,
		},
		{
			name: "master-insert-chain",
			source: `cicada 2
import "std/fx"
track lead acid { insert = fx.warm-drive }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
master { insert = fx.master-air -> fx.master-glue }
`,
		},
		{
			name: "pump-sidechain-and-slap-delay",
			source: `cicada 2
import "std/fx"
track lead acid { send fx.slap-delay = 0.3 }
pattern riff { c3 . e3 . g3 . c4 . }
scene main { lead = riff }
song { main }
bus music { insert = fx.pump-sidechain }
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, energy := renderStdTestScore(t, tc.source)
			if energy <= 0 {
				t.Fatalf("%s produced zero energy", tc.name)
			}
		})
	}
}

func TestStdProPresetsParseValidateAndRender(t *testing.T) {
	t.Run("kit-ukg", func(t *testing.T) {
		p, _, _ := renderStdTestScore(t, `cicada 2
import "std/presets"
track drums presets.kit-ukg {}
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... ch: x.x.x.x.x.x.x.x. }
scene main { drums = beat }
song { main }
`)
		if p.Tracks[0].Kind != "drums" {
			t.Fatalf("kit-ukg lowered kind = %q, want drums", p.Tracks[0].Kind)
		}
	})

	t.Run("glass-bell-harmonic", func(t *testing.T) {
		p, cfg, _ := renderStdTestScore(t, `cicada 2
import "std/presets"
track bells presets.glass-bell {}
pattern melody notes { c4 . e4 . g4 . c5 . }
scene main { bells = melody }
song { main }
`)
		if cfg.Track[0].Kind != engine.VoiceKeys || cfg.Track[0].Keys.Patch != keyboard.ID("bell_keys") {
			t.Fatalf("glass-bell native patch = %+v", cfg.Track[0])
		}
		if !p.NeedsKeysEngine() {
			t.Fatal("glass-bell should report NeedsKeysEngine() == true")
		}
		for _, want := range []struct {
			key string
			val float64
		}{
			{"op2_ratio", 2},
			{"op3_pan", 0},
			{"op4_ratio", 4},
			{"op5_ratio", 3},
			{"op5_output", 0},
		} {
			got := p.Tracks[0].Params[want.key]
			if got.Number == nil || *got.Number != want.val {
				t.Fatalf("glass-bell param %s = %+v, want %v", want.key, got, want.val)
			}
		}
	})

	t.Run("m1-organ-bass", func(t *testing.T) {
		p, cfg, _ := renderStdTestScore(t, `cicada 2
import "std/presets"
track bass presets.m1-organ-bass {}
pattern riff notes { g2 . g2 . bb2 . c3 . }
scene main { bass = riff }
song { main }
`)
		if cfg.Track[0].Kind != engine.VoiceKeys || cfg.Track[0].Keys.Patch != keyboard.ID("organ_jazz") {
			t.Fatalf("m1-organ-bass native patch = %+v", cfg.Track[0])
		}
		if !p.NeedsKeysEngine() {
			t.Fatal("m1-organ-bass should report NeedsKeysEngine() == true")
		}
		for _, want := range []struct {
			key string
			val float64
		}{
			{"octave", 2},
			{"drawbar1", 8},
			{"drawbar2", 0},
			{"drawbar3", 8},
			{"drawbar4", 6},
			{"drawbar6", 0},
			{"rotary_mix", 0.10},
		} {
			got := p.Tracks[0].Params[want.key]
			if got.Number == nil || *got.Number != want.val {
				t.Fatalf("m1-organ-bass param %s = %+v, want %v", want.key, got, want.val)
			}
		}
		if got := p.Tracks[0].Params["percussion"].Text; got != "second" {
			t.Fatalf("m1-organ-bass percussion = %q, want second", got)
		}
		if got := p.Tracks[0].Params["percussion_fast"].Text; got != "fast" {
			t.Fatalf("m1-organ-bass percussion_fast = %q, want fast", got)
		}
	})

	for _, preset := range []struct {
		name     string
		wantKind engine.VoiceKind
		pattern  string
	}{
		{"wt-reese", engine.VoiceWavetable, "c2 . eb2 . g2 . c2 ."},
		{"wt-formant-lead", engine.VoiceWavetable, "c4 . eb4 . g4 . bb4 ."},
		{"wt-evolving-pad", engine.VoiceWavetable, "c3 . g3 . eb4 . d4 ."},
		{"gran-shimmer", engine.VoiceGranular, "c4 . g4 . b4 . e5 ."},
		{"gran-choir-pad", engine.VoiceGranular, "c3 . g3 . eb4 . g4 ."},
	} {
		t.Run(preset.name, func(t *testing.T) {
			p, cfg, _ := renderStdTestScore(t, "cicada 2\nimport \"std/presets\"\ntrack v presets."+preset.name+" {}\npattern p notes { "+preset.pattern+" }\nscene main { v = p }\nsong { main }\n")
			if cfg.Track[0].Kind != preset.wantKind {
				t.Fatalf("%s voice kind = %v, want %v", preset.name, cfg.Track[0].Kind, preset.wantKind)
			}
			if p.NeedsKeysEngine() {
				t.Fatalf("%s unexpectedly reported NeedsKeysEngine() == true", preset.name)
			}
		})
	}
}

func TestStdProCatalogFixturesRender(t *testing.T) {
	for lib, sources := range stdProFixtureSources {
		for idx, source := range sources {
			t.Run(lib+"/"+string(rune('a'+idx)), func(t *testing.T) {
				_, _, energy := renderStdTestScore(t, source)
				if energy <= 0 {
					t.Fatalf("%s fixture %d produced zero energy", lib, idx)
				}
			})
		}
	}
}

func TestStdProKitsAndSynthsAtAllSampleRatesAndCombinedImports(t *testing.T) {
	source := `cicada 2
import "std/drums"
import "std/synth"
import "std/presets"
import "std/fx"
track d1 drums.ukg { insert = fx.drum-snap -> fx.drum-glue }
track d2 drums.kit-808 {}
track d3 drums.kit-909 {}
track d4 drums.kit-dnb {}
track s1 synth.vox-chop { cutoff = 1900Hz vowel = 0.7 }
track s2 synth.reese-bass { cutoff = 460Hz res = 0.35 }
track s3 synth.sub-808 { punch = 0.75 drive = 0.4 }
track s4 synth.warm-pluck { cutoff = 720Hz bright = 2.4 }
track s5 synth.supersaw-lead { cutoff = 4400Hz detune = 0.015 }
track p1 presets.sub-808 {}
track p2 presets.suitcase-rhodes {}
track p3 presets.velvet-piano {}
pattern beat drums { bd: X...x...X...x... sd: ....X.......X... cp: ....x.......x... rs: ..x...x...x...x. ch: x.x.x.x.x.x.x.x. oh: ......x.......x. cb: ..x............. lt: ............x... ht: ..............x. cy: x............... }
pattern bass notes { g2 . g2 . bb2 . c3 . }
pattern lead notes { c4 . e4 . g4 . c5 . }
scene main { d1 = beat d2 = beat d3 = beat d4 = beat s1 = lead s2 = bass s3 = bass s4 = lead s5 = lead p1 = bass p2 = lead p3 = lead }
song { main }
master { insert = fx.master-clean -> fx.master-width -> fx.master-clip -> fx.master-limiter }
`
	t.Setenv("CICADA_LIBRARY", t.TempDir())
	root := t.TempDir()
	libraryWrite(t, root, "cicada.mod", "project combined\ncicada 2\nentry \"main.cicada\"\n")
	libraryWrite(t, root, "main.cicada", source)
	pinLibraryFixture(t, root)
	score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
	if err != nil || score == nil || hasErrors(ds) {
		t.Fatalf("LoadScore: err=%v ds=%+v", err, ds)
	}
	p, ds := FromScore(score)
	if p == nil || hasErrors(ds) {
		t.Fatalf("FromScore: ds=%+v", ds)
	}
	for _, rate := range []int{44100, 48000, 96000} {
		cfg, err := CompileEngine(p, rate, 128)
		if err != nil {
			t.Fatalf("CompileEngine(%d): %v", rate, err)
		}
		eng, err := engine.New(cfg)
		if err != nil || !eng.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
			t.Fatalf("engine.New/Play(%d): %v", rate, err)
		}
		var bufL, bufR [128]float32
		energy := 0.0
		for block := 0; block < 48; block++ {
			eng.Render(bufL[:], bufR[:])
			for i := range bufL {
				l, r := float64(bufL[i]), float64(bufR[i])
				if math.IsNaN(l) || math.IsInf(l, 0) || math.IsNaN(r) || math.IsInf(r, 0) {
					t.Fatalf("non-finite sample at rate=%d block=%d frame=%d", rate, block, i)
				}
				energy += l*l + r*r
			}
		}
		if energy == 0 {
			t.Fatalf("rate=%d produced zero energy", rate)
		}
	}
}

func TestOldStdFXAndPresetsPinsStillLoadAndRejectEdits(t *testing.T) {
	cases := []struct {
		name, imp, body, oldPin, needle, replacement string
	}{
		{
			name:        "std/drums",
			imp:         "std/drums",
			body:        "track k drums.circuit {}\npattern p drums { bd: x... sd: ..x. ch: x.x. }\nscene main { k = p }\nsong { main }\n",
			oldPin:      oldStdDrumsPin,
			needle:      "env(gate, 120ms)",
			replacement: "env(gate, 130ms)",
		},
		{
			name:        "std/synth",
			imp:         "std/synth",
			body:        "track bass synth.glassbass {}\npattern p { c2 . }\nscene main { bass = p }\nsong { main }\n",
			oldPin:      oldStdSynthPin,
			needle:      "cutoff = 540Hz",
			replacement: "cutoff = 580Hz",
		},
		{
			name:        "std/fx/v1",
			imp:         "std/fx",
			body:        "track bass acid { insert = fx.drive send fx.delay = 0.2 send fx.reverb = 0.2 }\npattern p { c3 . }\nscene main { bass = p }\nsong { main }\nbus music { insert = fx.comp }\n",
			oldPin:      oldStdFXPinV1,
			needle:      "gain = 9dB",
			replacement: "gain = 10dB",
		},
		{
			name:        "std/fx/v2",
			imp:         "std/fx",
			body:        "track bass acid { insert = fx.warm-drive send fx.slap-delay = 0.2 }\npattern p { c3 . }\nscene main { bass = p }\nsong { main }\nmaster { insert = fx.master-air -> fx.master-glue }\n",
			oldPin:      oldStdFXPinV2,
			needle:      "gain = 9dB",
			replacement: "gain = 10dB",
		},
		{
			name:        "std/fx/v3",
			imp:         "std/fx",
			body:        "track bass acid { insert = fx.stereo-phaser -> fx.ott-glue }\npattern p { c3 . }\nscene main { bass = p }\nsong { main }\n",
			oldPin:      oldStdFXPinV3,
			needle:      "gain = 9dB",
			replacement: "gain = 10dB",
		},
		{
			name:        "std/presets/v1",
			imp:         "std/presets",
			body:        "track bass presets.acid-squelch {}\npattern p { c3 . }\nscene main { bass = p }\nsong { main }\n",
			oldPin:      oldStdPresetsPinV1,
			needle:      "cutoff = 620Hz",
			replacement: "cutoff = 700Hz",
		},
		{
			name:        "std/presets/v2",
			imp:         "std/presets",
			body:        "track drums presets.kit-ukg {}\npattern p drums { bd: x... sd: ..x. ch: x.x. }\nscene main { drums = p }\nsong { main }\n",
			oldPin:      oldStdPresetsPinV2,
			needle:      "cutoff = 620Hz",
			replacement: "cutoff = 700Hz",
		},
		{
			name:        "std/presets/v3",
			imp:         "std/presets",
			body:        "track wt presets.wt-reese {}\npattern p notes { c2 . eb2 . }\nscene main { wt = p }\nsong { main }\n",
			oldPin:      oldStdPresetsPinV3,
			needle:      "cutoff = 620Hz",
			replacement: "cutoff = 700Hz",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CICADA_LIBRARY", t.TempDir())
			root := t.TempDir()
			libraryWrite(t, root, "cicada.mod", "project old-pin\ncicada 2\nentry \"main.cicada\"\n")
			libraryWrite(t, root, "main.cicada", "cicada 2\nimport \""+tc.imp+"\"\n"+tc.body)
			libraryWrite(t, root, "cicada.sum", "# cicada.sum: generated by cicada lib update\n"+tc.imp+" std sha256:"+tc.oldPin+"\n")
			score, ds, err := LoadScore(filepath.Join(root, "main.cicada"), nil)
			if err != nil || score == nil || len(ds) != 0 {
				t.Fatalf("old pin %s failed: err=%v ds=%+v", tc.name, err, ds)
			}
			lib, err := InspectLibrary(t.TempDir(), tc.imp)
			if err != nil {
				t.Fatal(err)
			}
			file := lib.Files[0]
			changed := strings.Replace(string(file.Source), tc.needle, tc.replacement, 1)
			if changed == string(file.Source) {
				t.Fatalf("test overlay did not modify %s", tc.name)
			}
			codes := pinCodes(t, tc.imp, "acid", tc.imp+" std sha256:"+tc.oldPin, map[string][]byte{file.Path: []byte(changed)})
			if !hasCode(codes, "CICADA-LIB-HASH") {
				t.Fatalf("changed %s loaded under old pin: %v", tc.name, codes)
			}
		})
	}
}
