package production

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

type sessionCompiler struct{}

func (sessionCompiler) Compile(source []byte, _ map[string][]byte) (*edit.Plan, error) {
	score, ds := notation.ParseEdition(source, 2)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, errors.New(d.Message)
		}
	}
	p, ds := project.FromScore(score)
	if p == nil {
		return nil, fmt.Errorf("%+v", ds)
	}
	return project.EditPlan(p, source), nil
}

const sessionFixture = `cicada 2
tempo 108
fx existing drive {}
fx safety limiter {}
track keys piano { level = -9dB pan = 0.2 insert = existing }
pattern motif { c4 . e4 . }
scene first { keys = motif }
song { first*4 }
master { insert = safety }
`

func TestSessionEdit(t *testing.T) {
	for _, preset := range Presets {
		for _, mode := range []string{"new", "voice", "rack"} {
			t.Run(preset.ID+"/"+mode, func(t *testing.T) {
				p := preset
				p.DelayDB, p.PlateDB = -22, -31
				target := Target{Mode: mode, Track: "keys", Prefix: "mine"}
				if mode == "new" {
					target.Track = "layer"
				}
				plan, err := SessionEdit(p, target)
				if err != nil {
					t.Fatal(err)
				}
				input := []byte(sessionFixture)
				plan.Revision = edit.Revision(input)
				data, err := json.Marshal(plan)
				if err != nil {
					t.Fatal(err)
				}
				var env edit.Envelope
				if err := json.Unmarshal(data, &env); err != nil {
					t.Fatal(err)
				}
				out, err := edit.Apply(input, env, edit.Options{Compiler: sessionCompiler{}})
				if err != nil {
					t.Fatal(err)
				}
				src := string(out.Source)
				for _, keep := range []string{"tempo 108", "level = -9dB", "pan = 0.2", "insert = existing", "pattern motif { c4 . e4 . }", "scene first { keys = motif }", "song { first*4 }", "master { insert = safety }"} {
					if !strings.Contains(src, keep) {
						t.Fatalf("lost %q\n%s", keep, src)
					}
				}
				if strings.Contains(src, "audition") || strings.Contains(src, "racks.") || strings.Contains(src, "import ") || strings.Contains(src, "pattern phrase") || strings.Contains(src, "master-glue") {
					t.Fatalf("copied audition score:\n%s", src)
				}
				if strings.Contains(src, "track "+target.Track+" mine_"+p.Instrument) != (mode != "rack") || strings.Contains(src, "colour = "+number(p.Colour)) != (mode != "rack") || strings.Contains(src, "send mine_dotted_echo = -22dB") != (mode != "voice") || strings.Contains(src, "send mine_bright_plate = -31dB") != (mode != "voice") {
					t.Fatalf("wrong edit scope:\n%s", src)
				}
				if mode != "voice" {
					var chain []string
					if mode == "rack" {
						chain = append(chain, "existing")
					}
					for _, effect := range p.Effects() {
						chain = append(chain, "mine_"+strings.ReplaceAll(effect, "-", "_"))
					}
					if len(chain) > 0 && !strings.Contains(src, "insert = "+strings.Join(chain, " -> ")) {
						t.Fatalf("incorrect chain order:\n%s", src)
					}
				}
				if !bytes.Equal(input, []byte(sessionFixture)) {
					t.Fatal("mutated input")
				}
			})
		}
	}
}

func TestSessionEditRefusals(t *testing.T) {
	for _, target := range []Target{{Mode: "other", Track: "ok"}, {Mode: "new", Track: "bad name"}, {Mode: "voice", Track: "keys", Prefix: "a} extra"}, {Mode: "rack", Track: "master"}, {Mode: "rack", Track: "keys", DropParams: true}} {
		if _, err := SessionEdit(Presets[0], target); err == nil {
			t.Fatalf("accepted %+v", target)
		}
	}
	p := Presets[0]
	p.Chain, p.DelayDB, p.PlateDB = "dry", -60, -60
	if _, err := SessionEdit(p, Target{Mode: "rack", Track: "keys"}); err == nil {
		t.Fatal("empty rack accepted")
	}
}

func TestCustomRackAuditionArchiveAndSessionAgree(t *testing.T) {
	p := Presets[0]
	p.Chain = "custom"
	p.Inserts = []string{"keys-chorus", "bass-focus", "vocal-deesser", "drums-compressor", "keys-warmth", "bass-highpass"}
	score, err := Score(p)
	if err != nil || !strings.Contains(score, "insert = racks."+strings.Join(p.Inserts, " -> racks.")) {
		t.Fatalf("wrong audition order: %v\n%s", err, score)
	}
	data, err := ZIP(p)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := ReadPatch(bytes.NewReader(data))
	if err != nil || !slices.Equal(p.Inserts, reloaded.Inserts) {
		t.Fatalf("custom patch changed: %#v %v", reloaded, err)
	}
	env, err := SessionEdit(reloaded, Target{Track: "keys", Prefix: "f", Mode: "rack"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := edit.Apply([]byte(sessionFixture), env, edit.Options{Compiler: sessionCompiler{}})
	if err != nil {
		t.Fatal(err)
	}
	chain := "insert = existing"
	for _, id := range p.Inserts {
		chain += " -> f_" + strings.ReplaceAll(id, "-", "_")
	}
	if !strings.Contains(string(out.Source), chain) {
		t.Fatalf("wrong session chain: %s", out.Source)
	}
	if _, err := WAV(p); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{nil, {"master-limiter"}, {"dotted-echo"}, {"bad name"}, {"keys-chorus", "keys-chorus"}, append(slices.Clone(p.Inserts), "drums-eq")} {
		p.Inserts = bad
		if _, err := Score(p); err == nil {
			t.Fatalf("invalid inserts accepted %v", bad)
		}
	}
	p.Chain, p.Inserts = "dry", []string{"keys-chorus"}
	if err := Validate(p); err == nil {
		t.Fatal("ignored inserts on named chain")
	}
}
