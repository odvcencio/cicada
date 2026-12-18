package format

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"m31labs.dev/cicada/kernel/fx/vocoder"
)

const Schema = "cicada.vocals.v1"

type Session struct {
	Schema   string            `json:"schema"`
	Seed     uint32            `json:"seed"`
	Duration int               `json:"duration_ms"`
	Room     int               `json:"stadium_pct"`
	Bank     map[string][]Take `json:"bank"`
	Cues     []Cue             `json:"cues"`
}
type Take struct {
	File     string `json:"file"`
	Root     int    `json:"root,omitempty"`
	Velocity int    `json:"velocity,omitempty"`
}
type Cue struct {
	Voice          string            `json:"voice"`
	At             int               `json:"at_ms"`
	Note           int               `json:"note,omitempty"`
	Velocity       int               `json:"velocity,omitempty"`
	Start          int               `json:"start_ms,omitempty"`
	End            int               `json:"end_ms,omitempty"`
	Pitch          int               `json:"cents,omitempty"`
	Length         int               `json:"length_pct,omitempty"`
	Gain           int               `json:"gain_db,omitempty"`
	Pan            int               `json:"pan,omitempty"`
	People         int               `json:"people,omitempty"`
	Spread         int               `json:"spread_ms,omitempty"`
	Width          int               `json:"width,omitempty"`
	Detune         int               `json:"detune,omitempty"`
	PA             bool              `json:"pa,omitempty"`
	Vocoder        *vocoder.Settings `json:"vocoder,omitempty"`
	VocoderChanges []VocoderChange   `json:"vocoder_changes,omitempty"`
}

// VocoderChange applies a patch at a 48 kHz frame offset from the start of
// the trimmed, pitch- and time-adjusted phrase, before crowd processing.
type VocoderChange struct {
	Frame int              `json:"frame"`
	Patch vocoder.Settings `json:"patch"`
}

func Parse(r io.Reader) (Session, error) {
	var s Session
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return s, fmt.Errorf("unexpected trailing input")
	}
	return s, s.Validate()
}

func (s Session) Validate() error {
	if s.Schema != Schema || s.Duration < 100 || s.Duration > 60000 || s.Room < 0 || s.Room > 100 || len(s.Cues) < 1 || len(s.Cues) > 256 {
		return fmt.Errorf("expected %s, 100–60000 ms, stadium 0–100 and 1–256 cues", Schema)
	}
	total := 0
	for name, takes := range s.Bank {
		if name == "" || len(takes) == 0 {
			return fmt.Errorf("empty voice or sample list")
		}
		for _, t := range takes {
			total++
			if total > 128 || !filepath.IsLocal(t.File) || strings.ContainsAny(t.File, "/\\") || !strings.EqualFold(filepath.Ext(t.File), ".wav") || t.Root < 0 || t.Root > 127 || t.Velocity < 0 || t.Velocity > 127 {
				return fmt.Errorf("invalid WAV, root or velocity in %q, maximum 128 samples", name)
			}
		}
	}
	for i, c := range s.Cues {
		var problem string
		switch {
		case len(s.Bank[c.Voice]) == 0:
			problem = "unknown voice"
		case c.At < 0 || c.At >= s.Duration:
			problem = "start time must be inside the mix"
		case c.Start < 0 || c.Start > 60000 || c.End < 0 || c.End > 60000 || c.End != 0 && c.End <= c.Start:
			problem = "invalid trim range"
		case c.Note < 0 || c.Note > 127 || c.Velocity < 0 || c.Velocity > 127:
			problem = "note and velocity must be 0–127"
		case c.Pitch < -600 || c.Pitch > 600 || c.Length != 0 && (c.Length < 70 || c.Length > 140):
			problem = "pitch must be within 600 cents and length 70–140 percent"
		case c.Gain < -60 || c.Gain > 12 || c.Pan < -100 || c.Pan > 100:
			problem = "gain must be −60 to 12 dB and pan −100 to 100"
		case c.People < 0 || c.People > 512 || c.Spread < 0 || c.Spread > 1500 || c.Width < 0 || c.Width > 100 || c.Detune < 0 || c.Detune > 400:
			problem = "crowd limits are 512 people, 1500 ms, width 100 and 400 cents"
		case c.Vocoder != nil && !c.Vocoder.Valid():
			problem = "vocoder requires root 24–84, chord 0–6, wave 0–3, attack 1–80 ms, release 10–600 ms and mix, brightness and clarity 0–100"
		case len(c.VocoderChanges) > 0 && c.Vocoder == nil:
			problem = "vocoder changes require a base vocoder"
		case len(c.VocoderChanges) > 4095:
			problem = "vocoder supports at most 4095 changes per cue"
		}
		if problem == "" {
			previous := 0
			for _, change := range c.VocoderChanges {
				if change.Frame <= previous || change.Frame >= (s.Duration-c.At)*48 {
					problem = "vocoder change frames must be strictly increasing and inside the remaining mix"
					break
				}
				if !change.Patch.Valid() {
					problem = "invalid vocoder change patch"
					break
				}
				previous = change.Frame
			}
		}
		if problem != "" {
			return fmt.Errorf("cue %d (%s): %s", i+1, c.Voice, problem)
		}
	}
	return nil
}
