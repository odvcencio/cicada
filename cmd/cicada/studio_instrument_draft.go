package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"

	"m31labs.dev/cicada/host/audition"
	"m31labs.dev/cicada/host/padsampler"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/kernel/seq"
)

func (s *studio) generateInstrumentSample(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Declaration            string
		Root, Velocity, GateMS int
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&request); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose an instrument graph, root, velocity, and hold time"})
		return
	}
	root, err := studioProjectRoot(s.path)
	var asset recording.Asset
	if err == nil {
		var name string
		var wav []byte
		name, wav, err = renderInstrumentSample(request.Declaration, request.Root, request.Velocity, request.GateMS)
		if err == nil {
			asset, err = recording.ImportVisualSample(root, name+".wav", wav)
		}
	}
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	studioJSON(w, 200, struct {
		Asset recording.Asset `json:"asset"`
		Root  int             `json:"root"`
	}{asset, request.Root})
}

func renderInstrumentSample(declaration string, root, velocity, gateMS int) (string, []byte, error) {
	if root < 0 || root > 127 || velocity < 1 || velocity > 127 || gateMS < 20 || gateMS > 3500 {
		return "", nil, fmt.Errorf("use a MIDI root from 0 to 127, velocity from 1 to 127, and hold time from 20 to 3500 ms")
	}
	definition, err := instrument.ParseDeclaration(declaration)
	if err != nil {
		return "", nil, err
	}
	meter, _ := seq.NewMeterMap([]seq.MeterChange{{Bar: 0, Meter: seq.Meter{Beats: 4, Unit: 4}}})
	ticks := (int64(gateMS)*2*seq.PPQ + 500) / 1000 // 120 BPM
	bars := int(max(1, meter.BarsUntil(ticks)))
	notes := fmt.Sprintf("note %d at=0ticks length=%dticks velocity=%d;", root, ticks, velocity)
	wav, err := renderInstrumentDraftScore(declaration, definition.Name, notes, bars)
	return definition.Name, wav, err
}

func (s *studio) previewInstrumentDraft(w http.ResponseWriter, r *http.Request) {
	var draft struct{ Declaration, Phrase string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&draft); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose an instrument declaration and audition phrase"})
		return
	}
	wav, err := renderInstrumentDraft(draft.Declaration, draft.Phrase)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	_, _ = w.Write(wav)
}

func renderInstrumentDraft(declaration, phrase string) ([]byte, error) {
	definition, err := instrument.ParseDeclaration(declaration)
	if err != nil {
		return nil, err
	}
	var notes string
	switch phrase {
	case "velocity":
		notes = `
	  note 60 at=0ticks length=520ticks velocity=34;
	  note 60 at=960ticks length=520ticks velocity=58;
	  note 60 at=1920ticks length=520ticks velocity=82;
	  note 60 at=2880ticks length=520ticks velocity=105;
	  note 60 at=3840ticks length=520ticks velocity=126;
	  note 48 at=4800ticks length=620ticks velocity=94;
	  note 72 at=5760ticks length=900ticks velocity=94;`
	case "sustain":
		notes = `note 60 at=0ticks length=5760ticks velocity=92;`
	default:
		return nil, fmt.Errorf("choose a velocity ladder or a held note")
	}
	return renderInstrumentDraftScore(declaration, definition.Name, notes, 2)
}

func renderInstrumentDraftScore(declaration, name, notes string, bars int) ([]byte, error) {
	audio, err := audition.Render(instrumentDraftScore(declaration, name, notes, bars), 48000, bars, .75)
	if err != nil {
		return nil, err
	}
	return padsampler.WAV(audio)
}

func instrumentDraftScore(declaration, name, notes string, bars int) []byte {
	var source bytes.Buffer
	meter, _ := seq.NewMeterMap([]seq.MeterChange{{Bar: 0, Meter: seq.Meter{Beats: 4, Unit: 4}}})
	ticks := meter.BarsTicks(0, int64(bars))
	fmt.Fprintf(&source, "cicada 2\ntempo 120\n%s\ntrack probe %s {}\npattern audition_notes performance length=%dticks {%s\n}\narrange { place probe_notes probe audition_notes { at=0ticks length=%dticks } }\n", declaration, name, ticks, notes, ticks)
	return source.Bytes()
}
