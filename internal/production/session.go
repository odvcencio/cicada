package production

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Target describes what enters the session. The audition phrase, tempo,
// seed, scene and mastering chain always stay in the audition project.
type Target struct {
	Mode          string `json:"mode"`
	Track         string `json:"track"`
	Prefix        string `json:"prefix,omitempty"`
	DropParams    bool   `json:"dropparams,omitempty"`
	AcceptChanges bool   `json:"acceptchanges,omitempty"`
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
	if len(env.Intents) == 0 {
		return empty, fmt.Errorf("choose an insert chain or turn up a send to add a rack")
	}
	return env, nil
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
