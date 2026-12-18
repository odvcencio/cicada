// Package production builds editable Sound desk auditions from validated patches.
package production

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

// Note positions and lengths are in sixteenth notes across two bars.
type Note struct {
	Step     int `json:"step"`
	Length   int `json:"length"`
	MIDI     int `json:"midi"`
	Velocity int `json:"velocity"`
}

// Patch contains the editable instrument, mix settings and performance.
type Patch struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Author      string   `json:"author,omitempty"`
	Description string   `json:"description,omitempty"`
	Instrument  string   `json:"instrument"`
	Synth       *Synth   `json:"synth,omitempty"`
	Chain       string   `json:"chain"`
	Rack        []Stage  `json:"rack,omitempty"`
	Inserts     []string `json:"inserts,omitempty"`
	Colour      float64  `json:"colour"`
	Motion      float64  `json:"motion"`
	LevelDB     float64  `json:"level_db"`
	Pan         float64  `json:"pan"`
	DelayDB     float64  `json:"delay_db"`
	PlateDB     float64  `json:"plate_db"`
	AttackMS    int      `json:"attack_ms"`
	ReleaseMS   int      `json:"release_ms"`
	Notes       []Note   `json:"notes"`
}

// Instruments lists the Sound desk instruments.
var Instruments = []string{"ember", "current", "flash", "vapor", "wire"}

// Chains lists the ordered rack effects used on the audition track.
var Chains = map[string][]string{
	"dry":   {},
	"warm":  {"keys-warmth"},
	"keys":  {"keys-warmth", "keys-chorus"},
	"bass":  {"bass-highpass", "bass-focus", "bass-compressor"},
	"drums": {"drums-eq", "drums-compressor"},
	"vocal": {"vocal-highpass", "vocal-compressor", "vocal-deesser"},
}

// MaxInserts bounds custom racks independently of the full session editor.
const MaxInserts = 6

// InsertChoices returns the stock track inserts, excluding master-only
// effects and returns. A patch can freely combine the factory chains.
func InsertChoices() []string {
	var ids []string
	for _, chain := range Chains {
		ids = append(ids, chain...)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// Effects returns the active insert order. The result is read-only.
func (p Patch) Effects() []string {
	if p.Chain == "rack" {
		var names []string
		for i, s := range p.Rack {
			if !s.Bypass {
				names = append(names, fmt.Sprintf("fx%d_%s", i+1, s.Kind))
			}
		}
		return names
	}
	if p.Chain == "custom" {
		return p.Inserts
	}
	return Chains[p.Chain]
}

// Validate checks every field before it can be written into a score.
func Validate(p Patch) error {
	if len(p.ID) < 1 || len(p.ID) > 48 || p.ID[0] == '-' || p.ID[len(p.ID)-1] == '-' {
		return fmt.Errorf("id must be 1 to 48 lowercase letters, digits or hyphens, without leading or trailing hyphens")
	}
	for _, c := range p.ID {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return fmt.Errorf("id must contain only lowercase letters, digits or hyphens")
		}
	}
	if !utf8.ValidString(p.Title) || strings.TrimSpace(p.Title) != p.Title || utf8.RuneCountInString(p.Title) < 1 || utf8.RuneCountInString(p.Title) > 80 {
		return fmt.Errorf("title must contain 1 to 80 characters without surrounding whitespace")
	}
	for _, c := range p.Title {
		if !unicode.IsPrint(c) {
			return fmt.Errorf("title must contain printable characters")
		}
	}
	for _, field := range []struct {
		name, text string
		limit      int
	}{{"author", p.Author, 64}, {"description", p.Description, 240}} {
		if !utf8.ValidString(field.text) || utf8.RuneCountInString(field.text) > field.limit || strings.IndexFunc(field.text, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return fmt.Errorf("%s must be at most %d printable characters", field.name, field.limit)
		}
	}
	if p.Instrument == "synth" {
		if p.Synth == nil {
			return fmt.Errorf("add a synth design to this instrument")
		}
		if err := p.Synth.validate(); err != nil {
			return err
		}
	} else if p.Synth != nil {
		return fmt.Errorf("choose synth to use a custom instrument")
	} else if !slices.Contains(Instruments, p.Instrument) {
		return fmt.Errorf("unknown instrument %q", p.Instrument)
	}
	if p.Chain != "rack" && len(p.Rack) > 0 {
		return fmt.Errorf("choose rack for adjustable effects")
	}
	if p.Chain == "rack" {
		if len(p.Inserts) != 0 || len(p.Rack) > MaxInserts {
			return fmt.Errorf("an editable rack takes up to %d effects and no fixed inserts", MaxInserts)
		}
		if _, err := p.activeStages(); err != nil {
			return err
		}
	} else if p.Chain == "custom" {
		if len(p.Inserts) == 0 || len(p.Inserts) > MaxInserts {
			return fmt.Errorf("choose 1 to %d inserts for a custom rack", MaxInserts)
		}
		choices := InsertChoices()
		for i, id := range p.Inserts {
			if !slices.Contains(choices, id) {
				return fmt.Errorf("unknown track insert %q", id)
			}
			if slices.Contains(p.Inserts[:i], id) {
				return fmt.Errorf("choose %s only once per rack", id)
			}
		}
	} else if _, ok := Chains[p.Chain]; !ok {
		return fmt.Errorf("unknown chain %q", p.Chain)
	} else if len(p.Inserts) != 0 {
		return fmt.Errorf("set chain to custom to specify an insert order")
	}
	for _, r := range []struct {
		name             string
		value, low, high float64
	}{
		{"colour", p.Colour, 0, 1},
		{"motion", p.Motion, 0, 1},
		{"level_db", p.LevelDB, -36, 0},
		{"pan", p.Pan, -1, 1},
		{"delay_db", p.DelayDB, -60, 0},
		{"plate_db", p.PlateDB, -60, 0},
	} {
		if math.IsNaN(r.value) || math.IsInf(r.value, 0) || r.value < r.low || r.value > r.high {
			return fmt.Errorf("%s must be between %g and %g", r.name, r.low, r.high)
		}
	}
	if p.AttackMS < 1 || p.AttackMS > 2000 {
		return fmt.Errorf("attack_ms must be between 1 and 2000")
	}
	if p.ReleaseMS < 10 || p.ReleaseMS > 5000 {
		return fmt.Errorf("release_ms must be between 10 and 5000")
	}
	if len(p.Notes) < 1 || len(p.Notes) > 64 {
		return fmt.Errorf("notes must contain 1 to 64 entries")
	}
	var active [32]int
	for i, n := range p.Notes {
		if n.Step < 0 || n.Step >= 32 || n.Length < 1 || n.Length > 32-n.Step || n.MIDI < 0 || n.MIDI > 127 || n.Velocity < 1 || n.Velocity > 127 {
			return fmt.Errorf("note %d must have a valid step, length, MIDI pitch and velocity", i)
		}
		for _, other := range p.Notes[:i] {
			if n.MIDI == other.MIDI && n.Step < other.Step+other.Length && other.Step < n.Step+n.Length {
				return fmt.Errorf("note %d overlaps another note of the same pitch", i)
			}
		}
		for step := n.Step; step < n.Step+n.Length; step++ {
			active[step]++
		}
	}
	voices := 4
	if p.Mono() {
		voices = 1
	}
	for _, count := range active {
		if count > voices {
			return fmt.Errorf("%s supports at most %d simultaneous notes", p.Instrument, voices)
		}
	}
	return nil
}

func number(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// Score returns the editable two-bar score at 128 BPM.
func Score(p Patch) (string, error) {
	if err := Validate(p); err != nil {
		return "", err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "cicada 2\nimport \"std/afterglow\"\nimport \"std/racks\"\n\ntitle %s\ntempo 128\nkey a minor\nseed 17\n\n", strconv.Quote(p.Title))
	voice := "afterglow." + p.Instrument
	if p.Synth != nil {
		voice = "desk_synth"
		fmt.Fprintf(&out, "instrument %s%s\n\n", voice, p.Synth.body())
	}
	chain := p.Effects()
	prefix := "racks."
	if p.Chain == "rack" {
		prefix = ""
		stages, err := p.activeStages()
		if err != nil {
			return "", err
		}
		for i, fx := range stages {
			fmt.Fprintf(&out, "fx %s %s {\n", chain[i], fx.kind)
			for _, s := range fx.settings {
				fmt.Fprintf(&out, "  %s = %s\n", s.name, s.value)
			}
			out.WriteString("}\n\n")
		}
	}
	fmt.Fprintf(&out, "track lead %s {\n  colour = %s\n  motion = %s\n  attack = %dms\n  release = %dms\n  level = %sdB\n  pan = %s\n", voice, number(p.Colour), number(p.Motion), p.AttackMS, p.ReleaseMS, number(p.LevelDB), number(p.Pan))
	if len(chain) > 0 {
		out.WriteString("  insert = ")
		for i, effect := range chain {
			if i > 0 {
				out.WriteString(" -> ")
			}
			out.WriteString(prefix + effect)
		}
		out.WriteByte('\n')
	}
	if p.DelayDB > -60 {
		fmt.Fprintf(&out, "  send racks.dotted-echo = %sdB\n", number(p.DelayDB))
	}
	if p.PlateDB > -60 {
		fmt.Fprintf(&out, "  send racks.bright-plate = %sdB\n", number(p.PlateDB))
	}
	out.WriteString("}\n\n")
	out.WriteString("pattern phrase performance length = 7680ticks {\n")
	notes := append([]Note(nil), p.Notes...)
	sort.SliceStable(notes, func(i, j int) bool {
		if notes[i].Step != notes[j].Step {
			return notes[i].Step < notes[j].Step
		}
		return notes[i].MIDI < notes[j].MIDI
	})
	for _, n := range notes {
		fmt.Fprintf(&out, "  note %d at = %dticks length = %dticks velocity = %d;\n", n.MIDI, n.Step*240, n.Length*240, n.Velocity)
	}
	out.WriteString("}\n\nscene audition { lead = phrase }\nsong { audition*2 }\n")
	if len(chain) > 0 {
		out.WriteString("\nmaster { insert = racks.master-glue -> racks.master-width -> racks.master-clip -> racks.master-limiter }\n")
	}
	return out.String(), nil
}

const manifest = "project sound-desk\ncicada 2\nentry \"main.cicada\"\n"

// projectFiles creates pins and checks the generated score entirely in memory.
func projectFiles(p Patch) (map[string][]byte, *notation.Score, error) {
	score, err := Score(p)
	if err != nil {
		return nil, nil, err
	}
	root := filepath.Join(os.TempDir(), "cicada-sound-desk")
	entry := filepath.Join(root, "main.cicada")
	files := project.MemoryFiles{Files: map[string][]byte{
		entry:                             []byte(score),
		filepath.Join(root, "cicada.mod"): []byte(manifest),
	}}
	sources, err := project.ReadSourcesIn(files, entry, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("read generated project: %w", err)
	}
	pins, _, err := sources.UpdateLibraries("")
	if err != nil {
		return nil, nil, fmt.Errorf("pin generated project: %w", err)
	}
	files.Files[filepath.Join(root, "cicada.sum")] = pins
	parsed, ds := sources.Parse()
	if parsed == nil || len(ds) != 0 {
		return nil, nil, fmt.Errorf("parse generated score: %+v", ds)
	}
	if compiled, ds := project.FromScore(parsed); compiled == nil || len(ds) != 0 {
		return nil, nil, fmt.Errorf("compile generated score: %+v", ds)
	}
	patch, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("encode patch: %w", err)
	}
	return map[string][]byte{
		"main.cicada": []byte(score),
		"cicada.mod":  []byte(manifest),
		"cicada.sum":  pins,
		"patch.json":  append(patch, '\n'),
	}, parsed, nil
}

// WAV leaves two seconds for the returns after the longest note release.
func WAV(p Patch) ([]byte, error) {
	return auditionWAV(p, 2, 2+float64(p.ReleaseMS)/1000)
}

// NoteWAV plays the first bar with the same graph and routing as the export.
func NoteWAV(p Patch) ([]byte, error) {
	return auditionWAV(p, 1, float64(p.ReleaseMS)/1000)
}

func auditionWAV(p Patch, bars int, tail float64) ([]byte, error) {
	_, score, err := projectFiles(p)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	_, err = render.WAV(score, render.Options{SampleRate: 48000, Bits: 24, Bars: bars, TailSec: tail}, &out)
	if err != nil {
		return nil, fmt.Errorf("render audition: %w", err)
	}
	return out.Bytes(), nil
}

// ZIP returns a pinned project and its editable patch settings.
func ZIP(p Patch) ([]byte, error) {
	files, _, err := projectFiles(p)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, name := range []string{"main.cicada", "cicada.mod", "cicada.sum", "patch.json"} {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetModTime(time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC))
		h.SetMode(0o644)
		f, err := w.CreateHeader(h)
		if err != nil {
			return nil, fmt.Errorf("create %s in project archive: %w", name, err)
		}
		if _, err := f.Write(files[name]); err != nil {
			return nil, fmt.Errorf("write %s in project archive: %w", name, err)
		}
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("close project archive: %w", err)
	}
	return out.Bytes(), nil
}
