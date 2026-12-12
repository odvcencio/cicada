package smf

import (
	"path/filepath"
	"reflect"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/project"
)

// legacyAppendStepOffset is appendStepOffset as it was before pattern feel:
// it adds the pattern's swing itself. It stays here so a test can show that a
// pattern with no feel exports the same notes through the new code.
func legacyAppendStepOffset(track *TrackChunk, pattern *seq.Pattern, absoluteStep, tickOffset int64, trackIndex, probabilityTrack, probabilitySlot, drumPitch uint8, isDrum bool, channel uint8, held *heldNote) {
	index := uint8(absoluteStep % int64(pattern.Len))
	// absoluteStep counts from the pattern's start, as the sequencer's local
	// step does, so the pass is the sequencer's loop iteration.
	pass := absoluteStep / int64(pattern.Len)
	step, err := seq.UnpackStep(pattern.Steps[index])
	if err != nil || !step.Gate || !seq.ProbabilityHit(step.Probability, pattern.Seed, probabilityTrack, probabilitySlot, pass, index) {
		return
	}
	start := tickOffset + absoluteStep*pattern.GridTicks()
	end := tickOffset + (absoluteStep+1)*pattern.GridTicks()
	// The pattern's own timing: swing on odd steps, plus any nudge or lane
	// swing. With no feel this is the swing delay alone.
	if (absoluteStep+tickOffset/pattern.GridTicks())&1 != 0 {
		start += (pattern.GridTicks()*int64(pattern.SwingPermille) + 500) / 1000
	} else {
		end += (pattern.GridTicks()*int64(pattern.SwingPermille) + 500) / 1000
	}
	if step.Tie {
		if held.valid && held.end == start {
			for i := 0; i < max(1, held.count); i++ {
				note := &track.Notes[held.index+i]
				note.Dur = max(note.Dur, end-note.Tick)
			}
			held.end, held.slide = end, false
		}
		return
	}
	chord := pattern.Chords[index]
	for ratchet := uint8(0); ratchet < step.Ratchet; ratchet++ {
		onset := seq.RatchetTick(start, end, step.Ratchet, ratchet)
		segmentEnd := end
		if ratchet+1 < step.Ratchet {
			segmentEnd = seq.RatchetTick(start, end, step.Ratchet, ratchet+1)
		}
		if ratchet == 0 && held.valid && held.end == start && held.slide && !isDrum && chord.Count == 0 {
			previous := &track.Notes[held.index]
			previous.Dur = max(int64(1), onset+1-previous.Tick)
		}
		gate := max(int64(30), (segmentEnd-onset)*int64(pattern.GatePercent)/100)
		pitch := uint8(int(step.Note) + int(pattern.Transpose))
		// The same humanize draw as playback.
		drawNote := step.Note
		// Playback's order: humanize, then an accent plays at 127, then the
		// velocity stays in 1 to 127.
		velocity := seq.HumanizeVelocity(step.Velocity, pattern.Humanize, pattern.Seed, probabilityTrack, probabilitySlot, pass, index, ratchet, drawNote)
		if velocity == 0 && !isDrum {
			velocity = 100
		}
		if step.Accent {
			velocity = 127
		}
		velocity = min(velocity, 127)
		if isDrum {
			pitch = drumPitch
		}
		held.index, held.count = len(track.Notes), 1
		if !isDrum && chord.Count > 0 {
			held.count = int(chord.Count)
		}
		for n := 0; n < held.count; n++ {
			if chord.Count > 0 {
				pitch = uint8(int(chord.Notes[n]) + int(pattern.Transpose))
			}
			track.Notes = append(track.Notes, Note{Tick: onset, Dur: gate, Note: pitch, Vel: velocity, Chan: channel, Track: trackIndex + 1})
		}
		held.end, held.slide, held.valid = end, step.Slide && !isDrum && ratchet+1 == step.Ratchet, true
	}
}

func loadFeelProject(t *testing.T, name string) *project.Project {
	t.Helper()
	score, diagnostics, err := project.LoadScore(filepath.Join("..", "examples", name), nil)
	if err != nil || score == nil {
		t.Fatalf("load %s: %v %v", name, err, diagnostics)
	}
	p, diagnostics := project.FromScore(score)
	if p == nil {
		t.Fatalf("compile %s: %v", name, diagnostics)
	}
	return p
}

func TestNoFeelExportMatchesLegacySwing(t *testing.T) {
	for _, name := range []string{"first-acid.cicada", "circuit-kit.cicada", "cicada-chorus.cicada"} {
		t.Run(name, func(t *testing.T) {
			cfg, err := project.CompileEngine(loadFeelProject(t, name), 48_000, 128)
			if err != nil {
				t.Fatal(err)
			}
			compared, swung := 0, 0
			check := func(pattern *seq.Pattern, pitch uint8, isDrum bool) {
				if pattern.Len == 0 || pattern.Performance != nil {
					return
				}
				if pattern.SwingPermille != 0 {
					swung++
				}
				for _, offset := range []int64{0, 4 * pattern.GridTicks(), 3 * pattern.GridTicks()} {
					var got, want TrackChunk
					var heldGot, heldWant heldNote
					for step := int64(0); step < 3*int64(pattern.Len); step++ {
						appendStepOffset(&got, pattern, step, offset, 0, 0, 0, pitch, isDrum, 0, &heldGot)
						legacyAppendStepOffset(&want, pattern, step, offset, 0, 0, 0, pitch, isDrum, 0, &heldWant)
					}
					if !reflect.DeepEqual(got, want) || heldGot != heldWant {
						t.Fatalf("offset %d: exported notes differ from the pre-feel code:\n%+v\n%+v", offset, got, want)
					}
					compared += len(got.Notes)
				}
			}
			for _, bank := range cfg.Patterns {
				for slot := range bank.Slots {
					if bank.Drums != nil {
						for lane := drum.Lane(0); lane < drum.LaneCount; lane++ {
							check(&bank.Drums[slot][lane], drum.MIDINotes[lane], true)
						}
						continue
					}
					check(&bank.Slots[slot], 0, false)
				}
			}
			if compared == 0 {
				t.Fatal("no notes were compared")
			}
			t.Logf("%d notes compared, %d swung patterns", compared, swung)
		})
	}
}

func TestExportPlaysFeel(t *testing.T) {
	file, err := FromProject(loadFeelProject(t, "feel/lane-swing.cicada"), 1)
	if err != nil {
		t.Fatal(err)
	}
	ticks := map[uint8][]int64{}
	for _, track := range file.Tracks {
		for _, note := range track.Notes {
			if note.Chan == 9 {
				ticks[note.Note] = append(ticks[note.Note], note.Tick)
			}
		}
	}
	if got := ticks[drum.MIDINotes[drum.BD]]; len(got) == 0 || got[0] != 9 {
		t.Errorf("bd ticks %v, want the first at 9", got)
	}
	if got := ticks[drum.MIDINotes[drum.SD]]; len(got) == 0 || got[0] != 981 {
		t.Errorf("sd ticks %v, want the first at 981", got)
	}
	// Hats: even sixteenths at 9 + 240*k, odd ones 115 ticks later.
	hats := ticks[drum.MIDINotes[drum.CH]]
	if len(hats) < 4 || hats[0] != 9 || hats[1] != 364 || hats[2] != 489 || hats[3] != 844 {
		t.Errorf("ch ticks %v, want 9 364 489 844 ...", hats)
	}
}
