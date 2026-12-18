package format

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// ParsePerformance reads the portable instrument's timed patches. Event zero
// becomes the cue's starting sound. Later events are offsets at the mix rate.
func ParsePerformance(data []byte) ([]VocoderChange, int, error) {
	if len(data) > 1<<20 {
		return nil, 0, fmt.Errorf("performance must be at most 1 MiB")
	}
	var doc struct {
		Schema string          `json:"schema"`
		Rate   int             `json:"rate"`
		Frames int             `json:"frames"`
		Events []VocoderChange `json:"events"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := performanceShape(d, 0); err != nil {
		return nil, 0, fmt.Errorf("invalid performance: %w", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, 0, fmt.Errorf("unexpected trailing performance data")
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, 0, fmt.Errorf("invalid performance: %w", err)
	}
	if doc.Schema != "cicada.vocoder.performance.v1" || doc.Rate != 48000 || doc.Frames < 1 || doc.Frames > 8640000 || len(doc.Events) < 1 || len(doc.Events) > 4096 {
		return nil, 0, fmt.Errorf("expected a 48 kHz performance with 1–8640000 frames and 1–4096 events")
	}
	for i, event := range doc.Events {
		if i == 0 && event.Frame != 0 || i > 0 && event.Frame <= doc.Events[i-1].Frame || event.Frame >= doc.Frames {
			return nil, 0, fmt.Errorf("event frames must start at zero and increase within the performance")
		}
		if !event.Patch.Valid() {
			return nil, 0, fmt.Errorf("invalid vocoder patch at event %d", i+1)
		}
	}
	return doc.Events, doc.Frames, nil
}

// Encoding/json accepts duplicate names, null integers and missing values.
// Check the exact field set before decoding. Zero is a valid value for several
// controls and cannot stand in for a missing control.
func performanceShape(d *json.Decoder, depth int) error {
	if depth > 4 {
		return fmt.Errorf("unexpected nesting")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	switch token {
	case nil:
		return fmt.Errorf("unexpected null value")
	case json.Delim('{'):
		fields := [...][]string{
			0: {"schema", "rate", "frames", "events"},
			2: {"frame", "patch"},
			3: {"root", "chord", "wave", "mix", "attack", "release", "brightness", "clarity"},
			4: nil,
		}
		keys := fields[depth]
		seen := 0
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			flag := 0
			for i, name := range keys {
				if key == name {
					flag = 1 << i
					break
				}
			}
			if flag == 0 || seen&flag != 0 {
				return fmt.Errorf("unknown or repeated field %v", key)
			}
			seen |= flag
			if err := performanceShape(d, depth+1); err != nil {
				return err
			}
		}
		if len(keys) == 0 || seen != (1<<len(keys))-1 {
			return fmt.Errorf("missing performance fields")
		}
		_, err = d.Token()
	case json.Delim('['):
		if depth != 1 {
			return fmt.Errorf("unexpected array")
		}
		for d.More() {
			if err := performanceShape(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}
