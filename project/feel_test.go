package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/notation"
)

func feelProject(t *testing.T, source string) (*Project, []notation.Diagnostic) {
	t.Helper()
	score, diagnostics := notation.Parse([]byte(source))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatalf("source parse: %+v", d)
		}
	}
	return FromScore(score)
}

func feelExample(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "examples", "feel", "lane-swing.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func lastMessage(diagnostics []notation.Diagnostic) string {
	for i := len(diagnostics) - 1; i >= 0; i-- {
		if diagnostics[i].Severity == "error" {
			return diagnostics[i].Code + ": " + diagnostics[i].Message
		}
	}
	return ""
}

func TestPatternFeelCompiles(t *testing.T) {
	p, diagnostics := feelProject(t, feelExample(t))
	if p == nil {
		t.Fatalf("example does not compile: %+v", diagnostics)
	}
	if feelBase(p) != 9 {
		t.Fatalf("base = %d, want 9", feelBase(p))
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Patterns[0].Drums == nil {
		t.Fatal("no drum lanes")
	}
	want := map[drum.Lane][2]uint16{drum.BD: {9, 0}, drum.SD: {21, 0}, drum.CH: {9, 481}}
	for lane, delaySwing := range want {
		got := cfg.Patterns[0].Drums[0][lane]
		if got.DelayTicks != delaySwing[0] || got.LaneSwing != delaySwing[1] {
			t.Errorf("lane %s: delay %d lane swing %d, want %d and %d", drum.Names[lane], got.DelayTicks, got.LaneSwing, delaySwing[0], delaySwing[1])
		}
	}
	if bass := cfg.Patterns[1].Slots[0]; bass.DelayTicks != 0 || bass.LaneSwing != 0 {
		t.Errorf("bass: delay %d lane swing %d, want 0 and 0", bass.DelayTicks, bass.LaneSwing)
	}
	if _, err := engine.New(cfg); err != nil {
		t.Fatalf("engine refuses the configuration: %v", err)
	}
}

func TestNegativeNudgeRefusedWithPerformance(t *testing.T) {
	const head = "cicada 2\ntempo 90\ninstrument glass { voice poly { out=sine(pitch)*env(gate,300ms)*0.1 } }\ntrack keys glass {}\ntrack bass acid {}\n"
	const solo = "pattern solo performance length=3840ticks %s{\n note 60 at=17ticks length=703ticks velocity=103;\n}\n"
	const tail = "scene main { keys=solo bass=line }\nsong { main }\n"
	for _, tc := range []struct{ name, solo, line, want string }{
		{"early nudge beside a performance", "", "nudge = -6ms",
			"CICADA-UNSUPPORTED: pattern line is nudged 9 ticks early, which starts every other step pattern 9 ticks later; performance pattern solo would not move with them. Nudge the other patterns later instead"},
		{"late nudge beside a performance is fine", "", "nudge = 6ms", ""},
		{"nudge on a performance", "nudge=6ms ", "nudge = 6ms",
			"CICADA-PARAM: performance pattern solo uses played timing; nudge is a step-grid setting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := head + strings.Replace(solo, "%s", tc.solo, 1) + "pattern line {\n " + tc.line + "\n 1 . . 1 . . 5 . 1 . . . 4 . 5 .\n}\n" + tail
			score, diagnostics := notation.Parse([]byte(source))
			for _, d := range diagnostics {
				if d.Severity == "error" {
					if tc.want != "" && d.Code+": "+d.Message == tc.want {
						return
					}
					t.Fatalf("source parse: %+v", d)
				}
			}
			p, diagnostics := FromScore(score)
			if tc.want == "" {
				if p == nil {
					t.Fatalf("refused: %+v", diagnostics)
				}
				return
			}
			if p != nil {
				t.Fatal("accepted")
			}
			if got := lastMessage(diagnostics); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNudgeRefusedWithArp(t *testing.T) {
	source := "cicada 2\ntempo 90\ninstrument glass { voice poly { out=sine(pitch)*env(gate,300ms)*0.1 } }\ntrack keys glass {}\npattern keys { arp = up\n nudge = 6ms\n 1 . 3 . 5 . 3 .\n}\nscene main { keys=keys }\nsong { main }\n"
	score, diagnostics := notation.Parse([]byte(source))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatalf("source parse: %+v", d)
		}
	}
	p, diagnostics := FromScore(score)
	if p != nil {
		t.Fatal("accepted")
	}
	if got, want := lastMessage(diagnostics), "CICADA-UNSUPPORTED: pattern keys uses nudge with arp, chord, scale_lock or strum, which is not implemented"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestNudgeLimit(t *testing.T) {
	p, diagnostics := feelProject(t, strings.Replace(feelExample(t), "nudge = -6ms", "nudge = -75ticks", 1))
	if p != nil {
		t.Fatal("a nudge past a quarter step was accepted")
	}
	if got, want := lastMessage(diagnostics), "CICADA-LIMIT: pattern line nudge is -75 ticks; the limit is a quarter of its step (60 ticks)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// An early nudge delays every pattern; a late nudge and a wide swing
	// together would reach the next step.
	late := strings.Replace(feelExample(t), "nudge = -6ms", "nudge = -60ticks", 1)
	late = strings.Replace(late, "swing_ch = 74%", "swing_ch = 75%\n  nudge_ch = 60ticks", 1)
	p, diagnostics = feelProject(t, late)
	if p != nil {
		t.Fatal("a hat delayed 120 ticks with 75% swing on a 240-tick step was accepted")
	}
	if got, want := lastMessage(diagnostics), "CICADA-LIMIT: pattern beat lane ch would play 240 ticks late on a 240-tick step; raise the earliest nudge in the score (pattern line, -60 ticks)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFeelSourceRoundTrip(t *testing.T) {
	p, diagnostics := feelProject(t, feelExample(t))
	if p == nil {
		t.Fatalf("example does not compile: %+v", diagnostics)
	}
	source, err := ToSource(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"nudge = -9ticks", "swing_ch = 74%", "nudge_sd = 12ticks"} {
		if !strings.Contains(string(source), line) {
			t.Errorf("source lacks %q:\n%s", line, source)
		}
	}
	again, diagnostics := feelProject(t, string(source))
	if again == nil {
		t.Fatalf("written source does not compile: %+v\n%s", diagnostics, source)
	}
	for i := range p.Patterns {
		if p.Patterns[i].NudgeTicks != again.Patterns[i].NudgeTicks || !reflect.DeepEqual(p.Patterns[i].LaneFeel, again.Patterns[i].LaneFeel) {
			t.Errorf("pattern %s changed: %+v %+v -> %+v %+v", p.Patterns[i].ID, p.Patterns[i].NudgeTicks, p.Patterns[i].LaneFeel, again.Patterns[i].NudgeTicks, again.Patterns[i].LaneFeel)
		}
	}
}

func TestNoFeelConfigUnchanged(t *testing.T) {
	source := "cicada 2\ntempo 90\ntrack drums drums {}\ntrack bass acid {}\npattern beat drums {\n  swing = 57%\n  bd: X... .... X.x. ....\n}\npattern line {\n  1 . . 1 . . 5 . 1 . . . 4 . 5 .\n}\nscene main { drums = beat bass = line }\nsong { main }\n"
	p, diagnostics := feelProject(t, source)
	if p == nil {
		t.Fatalf("score does not compile: %+v", diagnostics)
	}
	if feelBase(p) != 0 {
		t.Fatalf("base = %d", feelBase(p))
	}
	cfg, err := CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DelayTicks", "LaneSwing", "patternFeel"} {
		if strings.Contains(string(data), key) {
			t.Errorf("a score with no feel gained the key %s in its engine configuration", key)
		}
	}
	project, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"nudge_ticks", "lane_feel"} {
		if strings.Contains(string(project), key) {
			t.Errorf("a score with no feel gained the key %s in its project", key)
		}
	}
}

func TestUnplayedFeelDoesNotMoveSong(t *testing.T) {
	for name, source := range map[string]string{
		"unused pattern":   "cicada 2\ntempo 90\ntrack drums drums {}\ntrack bass acid {}\npattern beat drums {\n  bd: X... .... X.x. ....\n}\npattern line {\n  1 . . 1 . . 5 . 1 . . . 4 . 5 .\n}\npattern spare {\n  nudge = -40ticks\n  1 . . . . . . . . . . . . . . .\n}\nscene main { drums = beat bass = line }\nsong { main }\n",
		"lane with no hit": "cicada 2\ntempo 90\nkey a dorian\ntrack drums drums {}\npattern beat drums {\n swing_cy = 60%\n nudge_oh = -30ticks\n bd: X...\n}\nscene main { drums = beat }\nsong { main }\n",
	} {
		t.Run(name, func(t *testing.T) {
			p, diagnostics := feelProject(t, source)
			if p == nil {
				t.Fatalf("refused: %+v", diagnostics)
			}
			if base := feelBase(p); base != 0 {
				t.Fatalf("base = %d, want 0: a part that never sounds moved the song", base)
			}
			cfg, err := CompileEngine(p, 48000, 128)
			if err != nil {
				t.Fatal(err)
			}
			for _, bank := range cfg.Patterns {
				for slot := range bank.Slots {
					if bank.Slots[slot].DelayTicks != 0 {
						t.Errorf("slot %d has delay %d", slot, bank.Slots[slot].DelayTicks)
					}
				}
			}
		})
	}
	// An unused pattern's values are still checked.
	bad := "cicada 2\ntempo 90\ntrack bass acid {}\npattern line { 1 . . 1 }\npattern spare {\n  nudge = -200ticks\n  1 . . .\n}\nscene main { bass = line }\nsong { main }\n"
	if p, _ := feelProject(t, bad); p != nil {
		t.Fatal("an unused pattern's out-of-limit nudge was accepted")
	}
}

func TestFeelRefusalWording(t *testing.T) {
	const head = "cicada 2\ntempo 90\ntrack bass acid {}\n"
	for name, tc := range map[string]struct{ source, want string }{
		"limit in ms": {head + "pattern line {\n nudge = 40ms\n 1 . . 1\n}\nscene main { bass = line }\nsong { main }\n", ""},
		"limit in ms refused": {head + "pattern line {\n nudge = 100ms\n 1 . . 1\n}\nscene main { bass = line }\nsong { main }\n",
			"CICADA-LIMIT: pattern line nudge is 144 ticks; the limit is a quarter of its step (60 ticks, 41.7 ms at 90 BPM)"},
		"swing decimals": {"cicada 2\ntempo 90\ntrack drums drums {}\npattern beat drums {\n swing_ch = 74.555%\n ch: x.x.\n}\nscene main { drums = beat }\nsong { main }\n", "swing_ch supports at most two decimals"},
	} {
		t.Run(name, func(t *testing.T) {
			p, diagnostics := feelProject(t, tc.source)
			if tc.want == "" {
				if p == nil {
					t.Fatalf("refused: %+v", diagnostics)
				}
				return
			}
			if p != nil {
				t.Fatal("accepted")
			}
			if got := lastMessage(diagnostics); !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want it to contain %q", got, tc.want)
			}
		})
	}
	// A scale_lock pattern is named for what it is.
	source := "cicada 2\ntempo 90\nkey a minor\ntrack bass acid {}\ntrack lead acid {}\npattern a { nudge = -6ms\n 1 . . 1 }\npattern b { scale_lock = minor\n 1 . 3 . }\nscene main { bass = a lead = b }\nsong { main }\n"
	p, diagnostics := feelProject(t, source)
	if p != nil {
		t.Fatal("accepted")
	}
	if got := lastMessage(diagnostics); !strings.Contains(got, "scale_lock pattern b would not move") {
		t.Fatalf("got %q", got)
	}
}
