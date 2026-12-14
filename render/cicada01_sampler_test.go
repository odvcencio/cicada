package render

import (
	"math"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/kernel/voice/sample"
)

// cicada01Pack builds a three-note pack (60/64/67) with distinct constant
// PCM levels so each note's contribution is identifiable in a mix.
func cicada01Pack(releaseMS float64) *engine.PackFactory {
	cfg := sample.DefaultInstrumentConfig()
	cfg.Voices = 8
	cfg.Amp.Release = releaseMS
	pack := &engine.PackFactory{Config: cfg, SamplerName: "cicada01-main", ManifestPath: "packs/cicada01-main/manifest.json"}
	for i, note := range []uint8{60, 64, 67} {
		pcm := make([]float32, 4800)
		level := float32(0.1 * float64(i+1))
		for j := range pcm {
			pcm[j] = level
		}
		pack.Zones = append(pack.Zones, sample.Zone{
			Region:      sample.Region{Left: pcm, SampleRate: 48000, RootKey: note, End: len(pcm), Loop: true, LoopEnd: len(pcm)},
			KeyLow:      note, KeyHigh: note, VelocityLow: 1, VelocityHigh: 127,
			Layer: 64, Group: uint8(i + 1), Count: 1, Gain: 1,
		})
	}
	return pack
}

func cicada01Voice(t *testing.T, pack *engine.PackFactory) engine.StereoVoice {
	t.Helper()
	voice, err := pack.NewStereoVoice(48000)
	if err != nil {
		t.Fatal(err)
	}
	return voice
}

func cicada01Frames(voice engine.StereoVoice, n int) []float32 {
	out := make([]float32, n)
	for i := range out {
		out[i], _ = voice.NextStereo()
	}
	return out
}

func cicada01FirstNonzero(t *testing.T, name string, frames []float32) int {
	t.Helper()
	for i, v := range frames {
		if v != 0 {
			return i
		}
	}
	t.Fatalf("%s never sounded", name)
	return -1
}

// A 3-note chord attacks as one event: on the voice itself the mix is the
// exact sum of the three singles from the very first frame, which only
// holds when all three note-ons land before the same rendered frame.
func TestCICADA01ChordVoiceAttacksShareOneFrame(t *testing.T) {
	pack := cicada01Pack(180)
	chord := cicada01Voice(t, pack)
	for _, note := range []uint8{60, 64, 67} {
		if err := chord.NoteOn(note, 127); err != nil {
			t.Fatal(err)
		}
	}
	chordFrames := cicada01Frames(chord, 480)

	sum := make([]float32, len(chordFrames))
	for _, note := range []uint8{60, 64, 67} {
		single := cicada01Voice(t, pack)
		if err := single.NoteOn(note, 127); err != nil {
			t.Fatal(err)
		}
		frames := cicada01Frames(single, len(chordFrames))
		if frames[0] == 0 {
			t.Fatalf("note %d does not attack on the first frame", note)
		}
		for i := range sum {
			sum[i] += frames[i]
		}
	}
	if chordFrames[0] == 0 {
		t.Fatal("chord does not attack on the first frame")
	}
	for i := range sum {
		if math.Abs(float64(chordFrames[i]-sum[i])) > 1e-6 {
			t.Fatalf("frame %d: chord %g != sum of singles %g (attacks are not sample-aligned)", i, chordFrames[i], sum[i])
		}
	}
}

// The same shout through the scheduled engine: chord and each single-note
// pattern cross silence on the exact same rendered frame.
func cicada01Engine(t *testing.T, pack *engine.PackFactory, notes []uint8) *engine.Engine {
	t.Helper()
	cfg := engine.Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120000, Patterns: []engine.PatternBank{{}}}
	cfg.Track[0] = engine.TrackConfig{Kind: engine.VoicePrepared, Prepared: pack}
	p := seq.Pattern{Len: 4, GatePercent: 55}
	p.Steps[0], _ = seq.PackStep(seq.Step{Note: notes[0], Gate: true, Ratchet: 1, Probability: 100, Velocity: 127})
	if len(notes) > 1 {
		var chordNotes [4]uint8
		copy(chordNotes[:], notes)
		p.Chords[0] = seq.ChordStep{Notes: chordNotes, Count: uint8(len(notes))}
	}
	for i := 1; i < 4; i++ {
		p.Steps[i], _ = seq.PackStep(seq.Step{Ratchet: 1, Probability: 100})
	}
	cfg.Patterns[0].Slots[0] = p
	e, err := engine.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Push(cmd.Command{Op: cmd.OpSelectPattern, Track: 0, Index: 0}) || !e.Push(cmd.Command{Op: cmd.OpPlay, Track: 255}) {
		t.Fatal("pattern start rejected")
	}
	return e
}

func cicada01EngineFrames(t *testing.T, e *engine.Engine, n int) []float32 {
	t.Helper()
	out := make([]float32, n)
	var left, right [128]float32
	for at := 0; at < n; at += len(left) {
		step := min(len(left), n-at)
		e.Render(left[:step], right[:step])
		copy(out[at:at+step], left[:step])
	}
	var message cmd.Message
	for e.Poll(&message) {
		if message.Kind == cmd.Fault {
			t.Fatalf("engine faulted during chord render: %+v", message)
		}
	}
	return out
}

func TestCICADA01EngineChordAttacksShareOneFrame(t *testing.T) {
	const frames = 12000 // two steps at 120 BPM
	pack := cicada01Pack(180)
	chord := cicada01EngineFrames(t, cicada01Engine(t, pack, []uint8{60, 64, 67}), frames)
	chordFirst := cicada01FirstNonzero(t, "chord", chord)

	for _, note := range []uint8{60, 64, 67} {
		single := cicada01EngineFrames(t, cicada01Engine(t, pack, []uint8{note}), frames)
		first := cicada01FirstNonzero(t, "single", single)
		if first != chordFirst {
			t.Fatalf("note %d attacks at frame %d, chord attacks at frame %d: same-tick notes must share one frame", note, first, chordFirst)
		}
	}
	// The engine chord must start inside the first rendered block, not a
	// later one: a staggered per-note attack would push some notes' onsets
	// past the chord's first nonzero frame.
	if chordFirst >= 128 {
		t.Fatalf("chord first attack at frame %d, want within the first block", chordFirst)
	}
	gateEndEnergy := 0.0
	for _, v := range chord[3000:6000] {
		gateEndEnergy += float64(v * v)
	}
	if gateEndEnergy == 0 {
		t.Fatal("chord went silent inside its gate; notes did not sustain as a cohort")
	}
}

// Seven release overrides produce strictly ordered decay tails: longer
// release, more tail energy and a later last-nonzero frame.
func TestCICADA01ReleaseOverridesOrderDecayTails(t *testing.T) {
	releases := []float64{5, 20, 50, 120, 300, 700, 1500}
	energies := make([]float64, len(releases))
	last := make([]int, len(releases))
	for i, release := range releases {
		voice := cicada01Voice(t, cicada01Pack(release))
		if err := voice.NoteOn(60, 127); err != nil {
			t.Fatal(err)
		}
		cicada01Frames(voice, 480) // attack and sustain
		voice.NoteOff()
		tail := cicada01Frames(voice, 48000)
		for at, v := range tail {
			energies[i] += float64(v * v)
			if v != 0 {
				last[i] = at
			}
		}
		if energies[i] == 0 {
			t.Fatalf("release %gms produced no tail", release)
		}
	}
	for i := 1; i < len(releases); i++ {
		if energies[i] <= energies[i-1] {
			t.Fatalf("tail energy not ordered: release %gms energy %g <= release %gms energy %g",
				releases[i], energies[i], releases[i-1], energies[i-1])
		}
		if last[i] <= last[i-1] {
			t.Fatalf("tail length not ordered: release %gms ends at %d <= release %gms ends at %d",
				releases[i], last[i], releases[i-1], last[i-1])
		}
	}
}

// Missing attack zones name the sampler, the manifest and the note, on the
// pack voice, on a kit lane binding, and through kit preparation.
func TestCICADA01MissingZoneDiagnosticsNameFileAndLane(t *testing.T) {
	pack := cicada01Pack(180)

	voice := cicada01Voice(t, pack)
	err := voice.NoteOn(99, 100)
	if err == nil || !strings.Contains(err.Error(), "no attack zone") {
		t.Fatalf("missing-zone NoteOn error = %v, want a no-attack-zone error", err)
	}
	diag, ok := voice.(interface{ MissingZoneDiagnostic() string })
	if !ok {
		t.Fatal("pack voice does not expose MissingZoneDiagnostic")
	}
	for _, want := range []string{"cicada01-main", "packs/cicada01-main/manifest.json", "99", "100"} {
		if got := diag.MissingZoneDiagnostic(); !strings.Contains(got, want) {
			t.Fatalf("voice diagnostic %q does not contain %q", got, want)
		}
	}

	bank, err := pack.NewSamplerBank(48000)
	if err != nil {
		t.Fatal(err)
	}
	kit, err := drum.New(48000, 1)
	if err != nil {
		t.Fatal(err)
	}
	err = kit.SetSampler(drum.SD, bank, 38, 0, 0)
	if err == nil {
		t.Fatal("SetSampler accepted a note with no attack zone")
	}
	for _, want := range []string{"sd", "38", "cicada01-main", "packs/cicada01-main/manifest.json", "no attack sample"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("SetSampler error %q does not contain %q", err.Error(), want)
		}
	}

	cfg := engine.Config{SampleRate: 48000, MaxBlock: 128, Tracks: 1, MaxVoices: 8, BPMMilli: 120000, Seed: 1}
	cfg.Track[0].Kind = engine.VoiceDrums
	bindings := &[drum.LaneCount]engine.KitLaneBinding{}
	for lane := range bindings {
		bindings[lane].Kind = engine.KitLaneOff
	}
	bindings[drum.SD] = engine.KitLaneBinding{Kind: engine.KitLaneSampler, Pack: pack, SampleNote: 38, Sampler: "cicada01-kit"}
	cfg.Track[0].Kit = bindings
	_, err = engine.PrepareParamValidators(&cfg)
	if err == nil {
		t.Fatal("kit preparation accepted a missing sampler zone")
	}
	for _, want := range []string{"sd", "38", "cicada01-kit", "packs/cicada01-main/manifest.json"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("prepare error %q does not contain %q", err.Error(), want)
		}
	}
}
