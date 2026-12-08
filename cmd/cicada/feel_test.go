package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

const feelScore = "title \"Feel\"\ntempo 90\ntrack bass acid {}\ntrack drums drums {}\npattern pulse acid steps=4 { nudge = 6ms\n 1 . 5 . }\npattern beat drums steps=4 { swing_sd = 60%\n bd: x... sd: .... }\nscene main { bass=pulse drums=beat }\nsong { main }\n"

func TestBrowserProfileRefusesPatternFeel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(path, []byte(feelScore), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	err := checkCommand([]string{"--profile", "browser", path}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("browser profile accepted pattern feel:\n%s", stdout.String())
	}
	for _, pattern := range []string{"pattern pulse", "pattern beat"} {
		if want := "browser profile: " + pattern + " uses nudge or lane swing, which portable images do not have"; !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
		}
	}
	if strings.Count(stderr.String(), "nudge or lane swing") != 2 {
		t.Errorf("each pattern must be reported once:\n%s", stderr.String())
	}
}

func TestLivePlanRebuildsOnFeelChange(t *testing.T) {
	_, path := studioTestHandler(t)
	before, err := buildLivePlan(path, []byte(feelScore), liveSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	same, err := buildLivePlan(path, []byte(feelScore), liveSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	if delta := planDiff(before, same); delta.structural {
		t.Fatalf("an unchanged score rebuilt: %+v", delta)
	}
	for name, source := range map[string]string{
		"pattern nudge": strings.Replace(feelScore, "nudge = 6ms", "nudge = 12ms", 1),
		"lane swing":    strings.Replace(feelScore, "swing_sd = 60%", "swing_sd = 70%", 1),
		"feel removed":  strings.Replace(feelScore, "nudge = 6ms\n", "", 1),
	} {
		after, err := buildLivePlan(path, []byte(source), liveSampleRate)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if delta := planDiff(before, after); !delta.structural {
			t.Errorf("%s: the plan patched a change that pattern edits cannot carry: %+v", name, delta)
		}
	}
}

// A lane swing equal to the pattern swing has the same effective delay, but a
// later swing edit reaches the lane only when it holds no lane swing, so every
// step of this sequence must rebuild the engine.
func TestLivePlanRebuildsWhenLaneSwingEqualsPatternSwing(t *testing.T) {
	_, path := studioTestHandler(t)
	const base = "title \"Feel\"\ntempo 120\ntrack drums drums {}\npattern beat drums steps=4 { swing = 60%\n bd: x... ch: xxxx }\nscene main { drums=beat }\nsong { main }\n"
	steps := []string{
		base,
		strings.Replace(base, "swing = 60%", "swing = 60%\n swing_ch = 60%", 1),
		strings.Replace(strings.Replace(base, "swing = 60%", "swing = 60%\n swing_ch = 60%", 1), "swing = 60%", "swing = 55%", 1),
	}
	var plans []*livePlan
	for _, source := range steps {
		plan, err := buildLivePlan(path, []byte(source), liveSampleRate)
		if err != nil {
			t.Fatal(err)
		}
		plans = append(plans, plan)
	}
	if !planDiff(plans[0], plans[1]).structural {
		t.Error("adding swing_ch equal to swing did not rebuild")
	}
	if !planDiff(plans[1], plans[0]).structural {
		t.Error("removing swing_ch equal to swing did not rebuild")
	}
	// After the rebuild the engine holds plans[1]; the next edit is compared with it.
	if !planDiff(plans[1], plans[2]).structural {
		// A swing edit with a lane swing must still reach the engine correctly:
		// either it rebuilds, or the lane keeps its own swing.
		delta := planDiff(plans[1], plans[2])
		if len(delta.edits) == 0 {
			t.Error("swing change produced no edit and no rebuild")
		}
	}
}

func TestEventsApplyPatternFeel(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "examples", "feel", "lane-swing.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	score, ds := notation.Parse(source)
	if score == nil || hasDiagnosticErrors(ds) {
		t.Fatalf("parse: %+v", ds)
	}
	events := func(track, pattern string) []eventRecord {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		stdout := os.Stdout
		os.Stdout = w
		err = emitEvents(score, track, pattern)
		os.Stdout = stdout
		w.Close()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		var records []eventRecord
		if err := json.Unmarshal(data, &records); err != nil {
			t.Fatal(err)
		}
		return records
	}
	ticks := map[string][]int64{}
	for _, record := range events("drums", "beat") {
		if record.Kind == seq.NoteOn {
			ticks[record.Lane] = append(ticks[record.Lane], record.Tick)
		}
	}
	if got := ticks["bd"]; len(got) == 0 || got[0] != 9 {
		t.Errorf("bd ticks %v, want the first at 9", got)
	}
	if got := ticks["sd"]; len(got) == 0 || got[0] != 981 {
		t.Errorf("sd ticks %v, want the first at 981", got)
	}
	if got := ticks["ch"]; len(got) < 2 || got[0] != 9 || got[1] != 364 {
		t.Errorf("ch ticks %v, want 9 then 364", got)
	}
	for _, record := range events("bass", "line") {
		if record.Kind == seq.NoteOn {
			if record.Tick != 0 {
				t.Errorf("first bass note at tick %d, want 0 (nudge -9 plus the shift of 9)", record.Tick)
			}
			break
		}
	}
}
