package project

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

// loopEnergy compiles a two-bar score (4 s at 120 BPM), plays it with the
// engine's song loop on for 10 s, and returns the energy of each second and
// whether the engine still plays at the end. A parameter fault at the loop
// wrap stops the transport: the seconds from 4 on are then silent.
func loopEnergy(t *testing.T, src string) (energy [10]float64, playing bool) {
	t.Helper()
	score, ds := notation.Parse([]byte(src))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse: %+v", d)
		}
	}
	p, ds := FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("project: %+v", d)
		}
	}
	if p == nil {
		t.Fatal("no project")
	}
	if err := ValidateProject(p); err != nil {
		t.Fatalf("validate: %v", err)
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	cfg.LoopSong = true
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.Push(cmd.Command{Op: cmd.OpPlay, Track: 0xff})
	l, r := make([]float32, 128), make([]float32, 128)
	for sec := range energy {
		for b := 0; b < 48000/128; b++ {
			e.Render(l, r)
			for i := range l {
				energy[sec] += float64(l[i]*l[i]) + float64(r[i]*r[i])
			}
		}
	}
	return energy, e.Playing()
}

const compLoopHead = `cicada 2
tempo 120
key a minor
seed 5
track kick drums {}
track pad poly_keys {%s}
pattern four drums { bd: X... X... X... X... }
pattern chord { gate = 100% [1 3 5] - - - - - - - - - - - - - - - }
scene main { kick = four pad = chord }
song { main*2 }
`

const compLoopLanes = `automate duck.threshold {
  @2.1.1 -30dB
  @2.3.1 -20dB
}
automate duck.ratio {
  @2.1.1 4
  @2.3.1 8
}
automate duck.attack {
  @2.1.1 1ms
  @2.3.1 2ms
}
`

// At the loop wrap a lane's controls return to their authored values through
// the engine's row check. A compressor written at the limit of its live rows,
// with a lane on each, must keep playing through the wrap: the track
// compressor at -60 dB, ratio 100 and 0.01 ms (rows track.comp.*), and the
// music bus's compressor at -40 dB, ratio 20 and 0.1 ms (rows fx.comp.*).
func TestCompressorAtItsLimitsLoopsWithLanes(t *testing.T) {
	for name, src := range map[string]string{
		"track compressor at the native limits": strings.Replace(compLoopHead, "%s", " insert = duck ", 1) +
			"fx duck comp { sidechain = kick threshold = -60dB ratio = 100 attack = 0.01ms makeup = 0dB }\n" + compLoopLanes,
		"group bus compressor at the native limits": strings.Replace(compLoopHead, "%s", " out = low ", 1) +
			"fx duck comp { sidechain = kick threshold = -60dB ratio = 100 attack = 0.01ms makeup = 0dB }\nbus low { out = master insert = duck }\n", // a group bus compressor has no live rows: no lanes
		"music bus compressor at its live rows' limits": strings.Replace(compLoopHead, "%s", "", 1) +
			"fx duck comp { sidechain = kick threshold = -40dB ratio = 20 attack = 0.1ms makeup = 0dB }\nbus music { insert = duck }\n" + compLoopLanes,
	} {
		energy, playing := loopEnergy(t, src)
		if !playing {
			t.Errorf("%s: the engine stopped", name)
		}
		for sec := 4; sec < len(energy); sec++ {
			if energy[sec] == 0 {
				t.Errorf("%s: silent in second %d (the loop wrap is at 4 s): energies %.3f", name, sec, energy)
				break
			}
		}
	}
}

// The written range of every row that has a live row matches that row's range
// wherever a live row can be reached, so a written value never meets a row
// check that refuses it. Rows whose written range differs from the registry
// row: only fx.comp.threshold, ratio and attack, which a track or group bus
// compressor writes at the range of track.comp.* (the live rows it has) and
// the music bus's compressor writes at the fx.comp.* range
// (CompMusicLimitError).
func TestWrittenRangeMatchesTheLiveRow(t *testing.T) {
	differs := map[string]bool{}
	for _, row := range paramdefs.Registry {
		if !row.Live || !strings.HasPrefix(row.ID, "fx.") {
			continue
		}
		parts := strings.Split(row.ID, ".")
		written, ok := paramdefs.DeviceParam(parts[1], row.Source, false)
		if !ok {
			t.Errorf("%s: no written-setting descriptor", row.ID)
			continue
		}
		if written.Min != row.Min || written.Max != row.Max {
			differs[row.ID] = true
		}
	}
	for _, id := range []string{"fx.comp.threshold", "fx.comp.ratio", "fx.comp.attack"} {
		if !differs[id] {
			t.Errorf("%s: expected a wider written range", id)
		}
		delete(differs, id)
	}
	if len(differs) != 0 {
		t.Errorf("rows whose written range differs from their live row: %v", differs)
	}
	for track, fxRow := range map[string]string{"track.comp.threshold": "fx.comp.threshold", "track.comp.ratio": "fx.comp.ratio", "track.comp.attack": "fx.comp.attack"} {
		live, _ := paramdefs.Lookup(track)
		written, _ := paramdefs.DeviceParam("comp", strings.TrimPrefix(fxRow, "fx.comp."), false)
		if live.Min != written.Min || live.Max != written.Max {
			t.Errorf("%s is %g..%g, the written range of the compressor is %g..%g", track, live.Min, live.Max, written.Min, written.Max)
		}
	}
}

// The class stays closed for every other track-level row a lane can reach: the
// written range of an inserted effect's setting equals its live row's range, so
// no written value meets a row check that refuses it at the loop wrap
// (track.eq.*, track.drive.*, chorus.* by descriptor; amp.* through the
// compiler, whose limits live in kernel/fx/ampcab).
func TestWrittenRangeMatchesEveryTrackLevelLiveRow(t *testing.T) {
	checked := 0
	for _, row := range paramdefs.Registry {
		var kind, name string
		switch {
		case strings.HasPrefix(row.ID, "track.eq."):
			kind, name = "eq", strings.TrimPrefix(row.ID, "track.eq.")
		case strings.HasPrefix(row.ID, "track.drive."):
			kind, name = "drive", strings.TrimPrefix(row.ID, "track.drive.")
		case strings.HasPrefix(row.ID, "chorus."):
			kind, name = "chorus", strings.TrimPrefix(row.ID, "chorus.")
		case strings.HasPrefix(row.ID, "amp."):
			name = strings.TrimPrefix(row.ID, "amp.")
			unit := "unit"
			if row.Unit == "dB" {
				unit = "db"
			}
			value := func(n float64) map[string]Value { return map[string]Value{name: {Unit: unit, Number: &n}} }
			for _, n := range []float64{row.Min, row.Max} {
				if _, err := AmpCabParamsFromValues(value(n)); err != nil {
					t.Errorf("%s: the compiler refuses the live row's bound %g: %v", row.ID, n, err)
				}
			}
			for _, n := range []float64{row.Min - 0.01, row.Max + 0.01} {
				if _, err := AmpCabParamsFromValues(value(n)); err == nil {
					t.Errorf("%s: the compiler accepts %g, outside the live row %g..%g", row.ID, n, row.Min, row.Max)
				}
			}
			checked++
			continue
		default:
			continue
		}
		written, ok := paramdefs.DeviceParam(kind, name, false)
		if !ok {
			t.Errorf("%s: no written-setting descriptor for %s %s", row.ID, kind, name)
			continue
		}
		if written.Min != row.Min || written.Max != row.Max {
			t.Errorf("%s is %g..%g, the written range of %s %s is %g..%g", row.ID, row.Min, row.Max, kind, name, written.Min, written.Max)
		}
		checked++
	}
	if checked < 13 {
		t.Errorf("walked only %d rows", checked)
	}
	t.Logf("%d track-level rows walked", checked)
}
