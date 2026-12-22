package claphost

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/internal/plugintest"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for cur := wd; ; {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatal("could not find go.mod")
		}
		cur = parent
	}
}

func clapIncludeDir(t *testing.T, root string) string {
	t.Helper()
	if env := strings.TrimSpace(os.Getenv("CLAP_INCLUDE")); env != "" {
		if _, err := os.Stat(filepath.Join(env, "clap", "clap.h")); err == nil {
			return env
		}
	}
	vendored := filepath.Join(root, "tools", "clap-freeze", "include")
	if _, err := os.Stat(filepath.Join(vendored, "clap", "clap.h")); err == nil {
		return vendored
	}
	t.Skip("CLAP headers not found; set CLAP_INCLUDE")
	return ""
}

func compileTestBinaries(t *testing.T) (workerPath, instrumentCLAP, clapNotesCLAP, effectCLAP string) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler cc not found")
	}
	root := repoRoot(t)
	inc := clapIncludeDir(t, root)
	binDir := t.TempDir()

	compile := func(out string, args ...string) string {
		t.Helper()
		fullArgs := append([]string{"-std=c11", "-O2", "-Wall", "-Wextra", "-I" + inc}, args...)
		fullArgs = append(fullArgs, "-o", out)
		cmd := exec.Command(cc, fullArgs...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compile %s: %v\n%s", out, err, output)
		}
		return out
	}

	workerPath = compile(filepath.Join(binDir, plugintest.WorkerName()), plugintest.WorkerArgs(root)...)
	instrumentCLAP = compile(filepath.Join(binDir, "instrument.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "instrument.c"))
	clapNotesCLAP = compile(filepath.Join(binDir, "instrument-notes.clap"),
		"-shared", "-fPIC", "-DTEST_CLAP_NOTES", filepath.Join(root, "tools", "clap-freeze", "testdata", "instrument.c"))
	effectCLAP = compile(filepath.Join(binDir, "effect.clap"),
		"-shared", "-fPIC", filepath.Join(root, "tools", "clap-freeze", "testdata", "effect.c"), "-lm")
	return workerPath, instrumentCLAP, clapNotesCLAP, effectCLAP
}

func TestDiscoverAndInspect(t *testing.T) {
	workerPath, instrumentCLAP, _, effectCLAP := compileTestBinaries(t)

	dirA := t.TempDir()
	dirB := t.TempDir()
	t.Setenv("CLAP_PATH", dirA)

	copyFile := func(src, dst string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0755); err != nil {
			t.Fatal(err)
		}
	}

	instDst := filepath.Join(dirA, "proof-inst.clap")
	copyFile(instrumentCLAP, instDst)
	// Also exercise macOS-style .clap bundle layout.
	bundleBin := filepath.Join(dirB, "nested", "ProofEffect.clap", "Contents", "MacOS", "ProofEffect")
	copyFile(effectCLAP, bundleBin)

	found, err := Discover(dirB, dirA) // dirA repeated to test deduplication
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	var gotInst, gotEff *DiscoveredPlugin
	for i := range found {
		if found[i].Path == instDst {
			gotInst = &found[i]
		}
		if found[i].Path == bundleBin {
			gotEff = &found[i]
		}
	}
	if gotInst == nil || gotEff == nil {
		t.Fatalf("Discover missing test plugins: %+v", found)
	}
	if len(gotInst.SHA256) != 64 || len(gotEff.SHA256) != 64 {
		t.Fatalf("invalid SHA256 digests: inst=%q eff=%q", gotInst.SHA256, gotEff.SHA256)
	}
	if gotEff.Bundle == "" || !strings.HasSuffix(gotEff.Bundle, "ProofEffect.clap") {
		t.Fatalf("expected bundle path for macOS-style bundle, got %q", gotEff.Bundle)
	}
	// Verify deterministic sorting by Path.
	for i := 1; i < len(found); i++ {
		if found[i-1].Path >= found[i].Path {
			t.Fatalf("Discover results not strictly sorted/deduped at index %d: %+v", i, found)
		}
	}

	// Inspect effect plugin parameters.
	insp, err := Inspect(workerPath, effectCLAP, "")
	if err != nil {
		t.Fatalf("Inspect effect: %v", err)
	}
	if insp.PluginID != "dev.cicada.effect-proof" || len(insp.Plugins) != 1 || len(insp.Parameters) != 2 {
		t.Fatalf("unexpected inspect result: %+v", insp)
	}
	if insp.Parameters[0].Name != "Gain" || insp.Parameters[0].Module != "Amp" || insp.Parameters[0].Max != 4 || !insp.Parameters[0].Automatable {
		t.Fatalf("unexpected param 0: %+v", insp.Parameters[0])
	}
	if insp.Parameters[1].Name != "Drive" || insp.Parameters[1].Module != "Saturation" || insp.Parameters[1].Default != 0 {
		t.Fatalf("unexpected param 1: %+v", insp.Parameters[1])
	}

	// Inspect instrument plugin (no CLAP_EXT_PARAMS -> empty parameters slice, no error).
	instInsp, err := Inspect(workerPath, instrumentCLAP, "dev.cicada.freeze-proof")
	if err != nil {
		t.Fatalf("Inspect instrument: %v", err)
	}
	if len(instInsp.Plugins) != 1 || len(instInsp.Parameters) != 0 {
		t.Fatalf("unexpected instrument inspect: %+v", instInsp)
	}
}

func TestFreezeInstrumentAndUnfreezeRoundTrip(t *testing.T) {
	workerPath, instrumentCLAP, clapNotesCLAP, _ := compileTestBinaries(t)

	for _, tc := range []struct {
		name   string
		plugin string
		score  string
		dialect string
	}{
		{
			name:    "song-midi",
			plugin:  instrumentCLAP,
			dialect: "midi1",
			score: `cicada 2
title "CLAP Freeze Song"
tempo 120

track keys piano {
  level = -3dB
}

pattern melody {
  c4 . e4 .
}

scene main {
  keys = melody
}

song {
  main*2
}
`,
		},
		{
			name:    "repeated-scene-clap-notes",
			plugin:  clapNotesCLAP,
			dialect: "clap",
			score: `cicada 2
title "Repeated Scene"
tempo 120

track keys piano {}
track bass fm_bass {}

pattern melody { c4 . e4 . }
pattern riff { c2 . g2 . }

scene a { keys = melody bass = riff }
scene b { keys = keep bass = off }

song { a b a }
`,
		},
		{
			name:    "arrange-midi",
			plugin:  instrumentCLAP,
			dialect: "midi1",
			score: `cicada 2
title "Arrange Freeze"
tempo 120

track keys piano {}

pattern melody {
  c4 . e4 .
}

arrange {
  place lead keys melody {
    at = @1.1.1
    length = 2bars
  }
}
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(projDir, "cicada.mod"), []byte("project test\ncicada 2\nentry \"main.cicada\"\n"), 0644); err != nil {
				t.Fatal(err)
			}
			scorePath := filepath.Join(projDir, "main.cicada")
			if err := os.WriteFile(scorePath, []byte(tc.score), 0644); err != nil {
				t.Fatal(err)
			}

			res, err := FreezeInstrument(context.Background(), FreezeOptions{
				ScorePath:  scorePath,
				Track:      "keys",
				PluginPath: tc.plugin,
				Tail:       500 * time.Millisecond,
				WorkerPath: workerPath,
				Write:      true,
			})
			if err != nil {
				t.Fatalf("FreezeInstrument: %v", err)
			}
			if res.Mode != "instrument" || res.NoteDialect != tc.dialect || !res.ScoreWritten {
				t.Fatalf("unexpected freeze result: %+v", res)
			}
			if res.LatencyFrames != 64 || res.Frames <= 0 || res.State == "" {
				t.Fatalf("missing latency/frames/state: %+v", res)
			}
			if _, err := os.Stat(res.MetadataFile); err != nil {
				t.Fatalf("missing provenance metadata file: %v", err)
			}
			var provMeta FreezeResult
			metaBytes, err := os.ReadFile(res.MetadataFile)
			if err != nil || json.Unmarshal(metaBytes, &provMeta) != nil || provMeta.AssetID != res.AssetID || provMeta.PluginSHA256 != res.PluginSHA256 {
				t.Fatalf("invalid provenance metadata: err=%v body=%s", err, metaBytes)
			}

			// Verify frozen WAV header and non-silent signal.
			f, err := os.Open(res.WAV)
			if err != nil {
				t.Fatal(err)
			}
			hdr, err := audioasset.ReadWAVHeader(f)
			f.Close()
			if err != nil || hdr.RateHz != 48000 || hdr.Channels != 2 || hdr.Encoding != "float" || hdr.Frames != res.Frames {
				t.Fatalf("unexpected WAV header %+v err=%v", hdr, err)
			}

			// Verify frozen score loads, passes VerifyAssets, and renders without error.
			loaded, ds, err := project.LoadScore(scorePath, nil)
			if err != nil || firstScoreError(ds) != nil {
				t.Fatalf("frozen score load failed: err=%v ds=%+v", err, ds)
			}
			if assetDs := project.VerifyAssets(loaded, projDir); len(assetDs) > 0 {
				t.Fatalf("frozen score asset verification failed: %+v", assetDs)
			}
			var rendered bytes.Buffer
			if _, err := render.WAV(loaded, render.Options{AssetRoot: projDir, AssetDir: projDir, SampleRate: 48000, Bits: 24, TailSec: 0}, &rendered); err != nil {
				t.Fatalf("render frozen score: %v", err)
			}

			// Unfreeze and verify exact score restoration.
			unres, err := Unfreeze(UnfreezeOptions{
				ScorePath: scorePath,
				Track:     "keys",
				Write:     true,
			})
			if err != nil {
				t.Fatalf("Unfreeze: %v", err)
			}
			if !unres.ScoreWritten || unres.SourceTrack != "keys" || unres.FrozenTrack != res.FrozenTrack {
				t.Fatalf("unexpected unfreeze result: %+v", unres)
			}
			afterUnfreeze, err := os.ReadFile(scorePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(afterUnfreeze) != tc.score {
				t.Fatalf("unfrozen score differs from original:\nwant:\n%s\ngot:\n%s", tc.score, string(afterUnfreeze))
			}
		})
	}
}

func TestFreezeEffectDeterministicGainLatencyAndState(t *testing.T) {
	workerPath, _, _, effectCLAP := compileTestBinaries(t)

	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "cicada.mod"), []byte("project fxtest\ncicada 2\nentry \"main.cicada\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	origScore := `cicada 2
title "Effect Freeze"
tempo 120

track bass fm_bass {
  mute = off
}

pattern riff {
  c2 . g2 .
}

scene main {
  bass = riff
}

song {
  main
}
`
	scorePath := filepath.Join(projDir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte(origScore), 0644); err != nil {
		t.Fatal(err)
	}

	// Render baseline stem directly to compare 2.0x gain output with 32-frame latency compensated.
	loaded, _, err := project.LoadScore(scorePath, nil)
	if err != nil {
		t.Fatal(err)
	}
	stemDir := filepath.Join(t.TempDir(), "stems")
	if _, err := render.Stems(loaded, render.Options{
		AssetRoot:  projDir,
		AssetDir:   projDir,
		SampleRate: 48000,
		Bits:       32,
		TailSec:    0,
		StemTracks: []string{"bass"},
	}, stemDir); err != nil {
		t.Fatal(err)
	}
	drySamples := readWAVFloat32Samples(t, filepath.Join(stemDir, "01-bass.wav"))

	res, err := FreezeEffect(context.Background(), FreezeOptions{
		ScorePath:  scorePath,
		Track:      "bass",
		PluginPath: effectCLAP,
		Params:     []ParamOverride{{ID: "Gain", Value: 2.0}, {ID: "1", Value: 0.0}},
		Tail:       100 * time.Millisecond,
		WorkerPath: workerPath,
		Write:      true,
	})
	if err != nil {
		t.Fatalf("FreezeEffect: %v", err)
	}
	if res.Mode != "effect" || res.LatencyFrames != 32 || res.State == "" || !res.ScoreWritten {
		t.Fatalf("unexpected effect freeze result: %+v", res)
	}
	wetSamples := readWAVFloat32Samples(t, res.WAV)
	if len(wetSamples) != len(drySamples)+2*4800 {
		t.Fatalf("unexpected wet sample count %d vs dry %d", len(wetSamples), len(drySamples))
	}

	var maxErr float64
	var peakDry float64
	for i := range drySamples {
		d := float64(drySamples[i])
		if math.Abs(d) > peakDry {
			peakDry = math.Abs(d)
		}
		diff := math.Abs(float64(wetSamples[i]) - 2.0*d)
		if diff > maxErr {
			maxErr = diff
		}
	}
	if peakDry < 0.01 {
		t.Fatalf("expected non-silent dry bass stem, peak=%v", peakDry)
	}
	if maxErr > 1e-5 {
		t.Fatalf("latency-compensated 2x effect output drifted from dry*2: maxErr=%g", maxErr)
	}

	// Re-apply saved .clap-state with no -param flags (should preserve Gain=2.0).
	if _, err := Unfreeze(UnfreezeOptions{ScorePath: scorePath, Track: "bass", Write: true}); err != nil {
		t.Fatal(err)
	}
	res2, err := FreezeEffect(context.Background(), FreezeOptions{
		ScorePath:  scorePath,
		Track:      "bass",
		PluginPath: effectCLAP,
		StatePath:  res.State,
		Tail:       0,
		WorkerPath: workerPath,
		Write:      false,
	})
	if err != nil {
		t.Fatalf("FreezeEffect from state: %v", err)
	}
	wet2 := readWAVFloat32Samples(t, res2.WAV)
	if !bytes.Equal(float32SliceBytes(wet2), float32SliceBytes(wetSamples[:len(drySamples)])) {
		t.Fatal("reloading saved .clap-state did not reproduce identical effect output")
	}

	// Verify Unfreeze with frozen track name works too.
	if _, err := FreezeEffect(context.Background(), FreezeOptions{
		ScorePath:  scorePath,
		Track:      "bass",
		PluginPath: effectCLAP,
		Tail:       0,
		WorkerPath: workerPath,
		Write:      true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Unfreeze(UnfreezeOptions{ScorePath: scorePath, Track: "bass_frozen", Write: true}); err != nil {
		t.Fatalf("Unfreeze by frozen track name: %v", err)
	}
	restored, err := os.ReadFile(scorePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != origScore {
		t.Fatalf("restored score differs:\nwant:\n%s\ngot:\n%s", origScore, string(restored))
	}
}

func TestWorkerTimeoutAndInvalidParamRejection(t *testing.T) {
	workerPath, _, _, effectCLAP := compileTestBinaries(t)

	projDir := t.TempDir()
	scorePath := filepath.Join(projDir, "main.cicada")
	if err := os.WriteFile(scorePath, []byte("cicada 2\ntempo 120\ntrack bass fm_bass {}\npattern r { c2 . }\nscene m { bass = r }\nsong { m }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Invalid param value out of range must fail cleanly.
	_, err := FreezeEffect(context.Background(), FreezeOptions{
		ScorePath:  scorePath,
		Track:      "bass",
		PluginPath: effectCLAP,
		Params:     []ParamOverride{{ID: "Gain", Value: 999.0}},
		WorkerPath: workerPath,
	})
	if err == nil || !strings.Contains(err.Error(), "worker stopped") {
		t.Fatalf("expected worker error for out-of-range param, got %v", err)
	}

	// Cancelled context must stop promptly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = FreezeEffect(ctx, FreezeOptions{
		ScorePath:  scorePath,
		Track:      "bass",
		PluginPath: effectCLAP,
		WorkerPath: workerPath,
	})
	if err == nil {
		t.Fatal("expected error for cancelled context")
	}
}

func readWAVFloat32Samples(t *testing.T, path string) []float32 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	hdr, err := audioasset.ReadWAVHeader(f)
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Encoding != "float" || hdr.BitDepth != 32 {
		t.Fatalf("expected float32 WAV, got %+v", hdr)
	}
	if _, err := f.Seek(hdr.DataOffset, 0); err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, hdr.Frames*int64(hdr.Channels)*4)
	if _, err := f.Read(raw); err != nil {
		t.Fatal(err)
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return out
}

func float32SliceBytes(s []float32) []byte {
	b := make([]byte, len(s)*4)
	for i, v := range s {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(v))
	}
	return b
}
