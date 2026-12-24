package production

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Target describes what enters the session. Phrase and master processing
// are included only when explicitly requested.
type Target struct {
	Mode            string `json:"mode"`
	Track           string `json:"track"`
	Prefix          string `json:"prefix,omitempty"`
	DropParams      bool   `json:"dropparams,omitempty"`
	AcceptChanges   bool   `json:"acceptchanges,omitempty"`
	KeepPhrase      bool   `json:"keepphrase,omitempty"`
	KeepMaster      bool   `json:"keepmaster,omitempty"`
	Meter           string `json:"meter,omitempty"`
	Arrangement     bool   `json:"arrangement,omitempty"`
	ArrangementEnd  int64  `json:"arrangement_end,omitempty"`
	phraseTrackKind string
}

// SetSessionProject records the destination timing used when placing a
// phrase. The caller must bind the resulting edit to the same score revision.
func (t *Target) SetSessionProject(p *project.Project) {
	if p == nil {
		return
	}
	t.phraseTrackKind = ""
	if t.Mode != "new" {
		for _, track := range p.Tracks {
			if track.ID != t.Track {
				continue
			}
			if track.Kind == "audio" || track.Kind == "drums" {
				t.phraseTrackKind = track.Kind
			}
			for _, kit := range p.Kits {
				if kit.ID == track.Kind {
					t.phraseTrackKind = "drums"
				}
			}
		}
	}
	t.Meter = "4/4"
	if p.Meter != nil {
		t.Meter = fmt.Sprintf("%d/%d", p.Meter.Numerator, p.Meter.Denominator)
	}
	t.Arrangement, t.ArrangementEnd = p.Arrange != nil, 0
	if p.Arrange != nil {
		for _, placement := range p.Arrange.Placements {
			if placement.AtTick < 0 || placement.LengthTicks < 0 || placement.AtTick > 1<<53-1-placement.LengthTicks {
				t.ArrangementEnd = -1
				return
			}
			t.ArrangementEnd = max(t.ArrangementEnd, placement.AtTick+placement.LengthTicks)
		}
		// An arrangement may end between bars. Place the phrase at the next
		// bar line in the destination meter.
		meter := p.MeterMap()
		t.ArrangementEnd = meter.BarStart(meter.BarsUntil(t.ArrangementEnd))
	}
}

// SessionEdit materializes the embedded library definitions as independent,
// editable voices and effects. A caller must supply the preconditions of the
// reviewed score before writing the envelope.
func SessionEdit(p Patch, t Target) (edit.Envelope, error) {
	var empty edit.Envelope
	if err := Validate(p); err != nil {
		return empty, err
	}
	switch t.Mode {
	case "voice":
	case "new", "rack":
		if t.DropParams || t.AcceptChanges {
			return empty, fmt.Errorf("only a voice change takes dropparams or acceptchanges")
		}
	default:
		return empty, fmt.Errorf("choose new, voice or rack")
	}
	if t.KeepPhrase {
		if t.phraseTrackKind != "" {
			return empty, fmt.Errorf("the audition phrase needs a pitched instrument track; %s tracks cannot receive it", t.phraseTrackKind)
		}
		meter, err := phraseMeterMap(t.Meter)
		if err != nil {
			return empty, err
		}
		phraseLength := meter.BarStart(2)
		if t.Arrangement && (t.ArrangementEnd < 0 || t.ArrangementEnd > 1<<53-1-phraseLength || !meter.IsBarLine(t.ArrangementEnd)) {
			return empty, fmt.Errorf("the phrase needs a valid bar boundary at the end of the arrangement")
		}
	}
	if t.KeepMaster && len(p.Effects()) == 0 {
		return empty, fmt.Errorf("this Sound desk patch has no mastering chain")
	}
	if !edit.ValidMixerIdentifier(t.Track) || t.Track == "music" || t.Track == "sfx" || t.Track == "master" {
		return empty, fmt.Errorf("choose a track name with up to 64 lowercase letters, digits, underscores or hyphens, starting with a letter or underscore")
	}
	if t.Prefix == "" {
		t.Prefix = t.Track[:min(len(t.Track), 40)]
	}
	if len(t.Prefix) > 40 || !edit.ValidMixerIdentifier(t.Prefix) {
		return empty, fmt.Errorf("use a local name prefix of up to 40 lowercase letters, digits, underscores or hyphens, starting with a letter or underscore")
	}
	catalog, err := definitions()
	if err != nil {
		return empty, err
	}
	env := edit.Envelope{Version: edit.EnvelopeVersion}
	add := func(in edit.Intent) { env.Intents = append(env.Intents, in) }
	set := func(field, value string) {
		add(&edit.SetParam{Entity: edit.EntityID("param:" + t.Track + "." + field), Value: literal(value)})
	}
	if t.Mode != "rack" {
		body, ok := catalog.voices[p.Instrument]
		if p.Synth != nil {
			body, ok = p.Synth.body(), true
		}
		if !ok {
			return empty, fmt.Errorf("missing instrument %q", p.Instrument)
		}
		name := t.Prefix + "_" + p.Instrument
		graph := "instrument " + name + body
		if t.Mode == "new" {
			add(&edit.AddInstrument{Track: t.Track, Declaration: graph})
		} else {
			add(&edit.SetTrackVoice{Track: t.Track, Voice: name, Declaration: graph, DropParams: t.DropParams, AcceptChanges: t.AcceptChanges})
		}
		set("colour", number(p.Colour))
		set("motion", number(p.Motion))
		set("attack", fmt.Sprintf("%dms", p.AttackMS))
		set("release", fmt.Sprintf("%dms", p.ReleaseMS))
		if t.Mode == "voice" {
			if t.KeepPhrase {
				if err := appendPhraseIntents(p, t, add); err != nil {
					return empty, err
				}
			}
			if t.KeepMaster {
				if err := appendMasterIntents(catalog, t, add); err != nil {
					return empty, err
				}
			}
			return env, nil
		}
		set("level", number(p.LevelDB)+"dB")
		set("pan", number(p.Pan))
	}
	effect := func(id, insertOn string, fx effectDefinition) (string, error) {
		if fx.kind == "" {
			return "", fmt.Errorf("missing rack effect %q", id)
		}
		name := t.Prefix + "_" + strings.ReplaceAll(id, "-", "_")
		settings := make(map[string]json.RawMessage, len(fx.settings))
		for _, s := range fx.settings {
			settings[s.name] = literal(s.value)
		}
		add(&edit.AddEffect{Name: name, EffectKind: fx.kind, Settings: settings, InsertOn: insertOn})
		return name, nil
	}
	stages, err := p.activeStages()
	if err != nil {
		return empty, err
	}
	for i, id := range p.Effects() {
		fx := catalog.effects[id]
		if p.Chain == "rack" {
			fx = stages[i]
		}
		if _, err := effect(id, t.Track, fx); err != nil {
			return empty, err
		}
	}
	for _, send := range []struct {
		id    string
		level float64
	}{{"dotted-echo", p.DelayDB}, {"bright-plate", p.PlateDB}} {
		if send.level <= -60 {
			continue
		}
		name, err := effect(send.id, "", catalog.effects[send.id])
		if err != nil {
			return empty, err
		}
		set("send."+name, number(send.level)+"dB")
	}
	if t.KeepPhrase {
		if err := appendPhraseIntents(p, t, add); err != nil {
			return empty, err
		}
	}
	if t.KeepMaster {
		if err := appendMasterIntents(catalog, t, add); err != nil {
			return empty, err
		}
	}
	if len(env.Intents) == 0 {
		return empty, fmt.Errorf("choose an insert chain or turn up a send to add a rack")
	}
	return env, nil
}

// phraseMeterMap accepts the same time signatures as a score. An omitted
// meter is 4/4, matching the project default.
func phraseMeterMap(meter string) (meterMap seq.MeterMap, err error) {
	if meter == "" {
		meter = "4/4"
	}
	beatsText, unitText, ok := strings.Cut(meter, "/")
	beats, beatErr := strconv.ParseInt(beatsText, 10, 64)
	unit, unitErr := strconv.ParseInt(unitText, 10, 64)
	if !ok || beatErr != nil || unitErr != nil || !seq.ValidMeter(beats, unit) {
		return meterMap, fmt.Errorf("cannot transfer the phrase into unsupported meter %q", meter)
	}
	meterMap, err = seq.NewMeterMap([]seq.MeterChange{{Bar: 0, Meter: seq.Meter{Beats: beats, Unit: unit}}})
	if err != nil {
		return meterMap, fmt.Errorf("cannot transfer the phrase into unsupported meter %q", meter)
	}
	return meterMap, nil
}

// appendPhraseIntents maps the desk's two 4/4 bars into two destination
// bars. Scaling absolute tick positions preserves relative timing and
// overlapping notes without cumulative rounding drift. The batch is one Undo step.
func appendPhraseIntents(p Patch, t Target, add func(edit.Intent)) error {
	meter, err := phraseMeterMap(t.Meter)
	if err != nil {
		return err
	}
	phraseLength := meter.BarStart(2)
	source, err := seq.NewMeterMap([]seq.MeterChange{{Bar: 0, Meter: seq.Meter{Beats: 4, Unit: 4}}})
	if err != nil {
		return err
	}
	sourceLength := source.BarStart(2)
	scale := func(tick int64) int64 { return (tick*phraseLength + sourceLength/2) / sourceLength }
	var notes []edit.TakeNote
	earliest := phraseLength
	for _, note := range p.Notes {
		at := scale(int64(note.Step) * seq.TicksPerStep)
		end := scale(int64(note.Step+note.Length) * seq.TicksPerStep)
		earliest = min(earliest, at)
		notes = append(notes, edit.TakeNote{Tick: at, EndTick: end, Note: note.MIDI, Velocity: note.Velocity})
	}
	pattern, scene := t.Prefix+"_phrase", t.Prefix+"_phrase_scene"
	if t.Arrangement {
		scene = ""
	} else {
		add(&edit.AddScene{Name: scene})
	}
	add(&edit.CreatePattern{Name: pattern, Track: t.Track, Steps: 32, Scene: scene, Starter: "empty"})
	add(&edit.RecordTake{Timing: "played", Recordings: []edit.Recording{{Track: t.Track, Pattern: pattern, Notes: notes}}})
	entity := edit.EntityID("pattern:" + pattern)
	add(&edit.ResizePerformance{Entity: entity, LengthTicks: phraseLength})
	// RecordTake anchors its loop to the first occupied bar. Restore any
	// silent first bar using the destination bar length.
	meterBar, _ := meter.BarAt(earliest)
	origin := meter.BarStart(meterBar)
	if origin > 0 {
		refs := make([]edit.NoteRef, 0, len(notes))
		for _, note := range notes {
			refs = append(refs, edit.NoteRef{At: note.Tick - origin, Length: note.EndTick - note.Tick, Pitch: note.Note, Velocity: note.Velocity})
		}
		add(&edit.EditNotes{Entity: entity, Op: "move", DT: origin, Notes: refs})
	}
	if t.Arrangement {
		add(&edit.AddPlacement{Name: t.Prefix + "_phrase_place", Settings: &edit.PlacementSettings{At: fmt.Sprintf("%dticks", t.ArrangementEnd), Length: fmt.Sprintf("%dticks", phraseLength), Track: t.Track, Content: pattern}})
	} else {
		add(&edit.AppendSongEntry{Scene: scene, Bars: 2})
	}
	return nil
}

// Append the Sound desk mastering chain after any existing master inserts.
// AddEffect checks names, route compatibility and the chain limit on each
// step, so a conflict refuses the entire batch without overwriting a chain.
func appendMasterIntents(catalog libraryDefinitions, t Target, add func(edit.Intent)) error {
	for _, id := range []string{"master-glue", "master-width", "master-clip", "master-limiter"} {
		fx, ok := catalog.effects[id]
		if !ok {
			return fmt.Errorf("missing master effect %q", id)
		}
		settings := make(map[string]json.RawMessage, len(fx.settings))
		for _, setting := range fx.settings {
			settings[setting.name] = literal(setting.value)
		}
		add(&edit.AddEffect{Name: t.Prefix + "_" + strings.ReplaceAll(id, "-", "_"), EffectKind: fx.kind, InsertOn: "master", Settings: settings})
	}
	return nil
}

// Keep numeric and boolean values typed. All other stock literals (e.g.
// 120ms, 1/8. or low_shelf) pass through the editor's unit and enum checks.
func literal(value string) json.RawMessage {
	if json.Valid([]byte(value)) {
		return json.RawMessage(value)
	}
	b, _ := json.Marshal(value)
	return b
}

type setting struct{ name, value string }
type effectDefinition struct {
	kind     string
	settings []setting
}
type libraryDefinitions struct {
	voices  map[string]string
	effects map[string]effectDefinition
}

// Read only the embedded standard libraries, never the user's project.
// Use the syntax tree so changes to a stock patch also reach the session.
var definitions = sync.OnceValues(func() (libraryDefinitions, error) {
	d := libraryDefinitions{voices: map[string]string{}, effects: map[string]effectDefinition{}}
	for _, path := range []string{"std/afterglow", "std/racks"} {
		lib, err := project.InspectLibrary("", path)
		if err != nil {
			return d, err
		}
		for _, file := range lib.Files {
			root, w, err := notation.ParseTree(file.Source)
			if err != nil {
				return d, err
			}
			for i := 0; i < root.NamedChildCount(); i++ {
				node := root.NamedChild(i)
				switch w.Type(node) {
				case "instrument_decl":
					name := w.Field(node, "name")
					d.voices[w.Text(name)] = string(file.Source[name.EndByte():node.EndByte()])
				case "fx_decl":
					fx := effectDefinition{kind: w.Text(w.Field(node, "kind"))}
					for j := 0; j < node.NamedChildCount(); j++ {
						field := node.NamedChild(j)
						if w.Type(field) == "param_decl" {
							fx.settings = append(fx.settings, setting{w.Text(w.Field(field, "name")), w.Text(w.Field(field, "value"))})
						}
					}
					d.effects[w.Text(w.Field(node, "name"))] = fx
				}
			}
		}
	}
	return d, nil
})
