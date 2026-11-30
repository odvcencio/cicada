package instrumentpack

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

const GraphSampleRate = 48000
const GraphRenderSlots = 512

// GraphRecipe records the inputs and frame geometry of a graph render. A
// rerender edits the declaration while keeping the geometry fixed.
type GraphRecipe struct {
	Version              int               `json:"version"`
	Declaration          string            `json:"declaration"`
	KeyLow               int               `json:"key_low"`
	KeyHigh              int               `json:"key_high"`
	KeyStep              int               `json:"key_step"`
	Velocities           []int             `json:"velocities"`
	HoldMS               int               `json:"hold_ms"`
	ReleaseMS            int               `json:"release_ms"`
	Extension            *GraphExtension   `json:"extension,omitempty"`
	PreviousDeclarations map[string]string `json:"previous_declarations,omitempty"`
}

// GraphExtension keeps added roots explicit. Changing a range endpoint need
// not shift the existing grid or remove a root at the original endpoint.
type GraphExtension struct {
	KeyLow     int   `json:"key_low"`
	KeyHigh    int   `json:"key_high"`
	Roots      []int `json:"roots,omitempty"`
	Velocities []int `json:"velocities,omitempty"`
}

// GraphBounds records the last automatic placement of an extended zone.
// A subsequent mapping edit leaves these reference bounds available.
type GraphBounds struct {
	KeyLow, KeyHigh, VelocityLow, VelocityHigh int
}

// GraphSample identifies the render inputs of one asset independently of
// the key or velocity at which a zone plays it.
type GraphSample struct {
	Note         int    `json:"note"`
	Velocity     int    `json:"velocity"`
	RecipeSHA256 string `json:"recipe_sha256"`
}

func (r GraphRecipe) Roots() []int {
	if r.KeyLow < 0 || r.KeyHigh > 127 || r.KeyLow > r.KeyHigh || r.KeyStep < 1 || r.KeyStep > 127 {
		return nil
	}
	var roots []int
	for pitch := r.KeyLow; pitch < r.KeyHigh; pitch += r.KeyStep {
		roots = append(roots, pitch)
	}
	return append(roots, r.KeyHigh)
}

func (r GraphRecipe) Frames() int { return (r.HoldMS + r.ReleaseMS) * (GraphSampleRate / 1000) }

func (r GraphRecipe) KeyRange() (int, int) {
	if r.Extension != nil {
		return r.Extension.KeyLow, r.Extension.KeyHigh
	}
	return r.KeyLow, r.KeyHigh
}

func (r GraphRecipe) RecordedVelocities() []int {
	if r.Extension == nil {
		return slices.Clone(r.Velocities)
	}
	velocities := append(slices.Clone(r.Velocities), r.Extension.Velocities...)
	slices.Sort(velocities)
	return velocities
}

func (r GraphRecipe) SHA256() string {
	// The original recipe binds the audio. Expanding the layout leaves old
	// sample provenance and the original synthesis inputs intact.
	r.Extension = nil
	r.PreviousDeclarations = nil
	encoded, _ := json.Marshal(r)
	return digest(encoded)
}

func (r GraphRecipe) Validate() error {
	if r.Version != 1 || !validGraphDeclaration(r.Declaration) {
		return fmt.Errorf("a graph recipe needs version 1 and one instrument declaration up to 256 KiB")
	}
	roots := r.Roots()
	if len(roots) == 0 {
		return fmt.Errorf("choose ordered MIDI keys from 0 to 127 and root spacing from 1 to 127")
	}
	if len(r.Velocities) < 1 || len(r.Velocities) > 8 {
		return fmt.Errorf("choose one to eight recorded velocities")
	}
	previous := 0
	for _, v := range r.Velocities {
		if v <= previous || v > 127 {
			return fmt.Errorf("recorded velocities must increase from 1 to 127")
		}
		previous = v
	}
	if r.HoldMS < 20 || r.HoldMS > 3500 || r.ReleaseMS < 0 || r.ReleaseMS > 2500 {
		return fmt.Errorf("choose a hold of 20–3500 ms and a release capture of 0–2500 ms")
	}
	slots := len(roots) * len(r.Velocities)
	if slots > GraphRenderSlots {
		return fmt.Errorf("%d recordings exceed the %d-recording limit; increase root spacing or use fewer velocities", slots, GraphRenderSlots)
	}
	if int64(slots)*int64(r.Frames())*8 > MaxPCMBytes {
		return fmt.Errorf("this render exceeds 256 MiB decoded PCM; shorten the render or use fewer roots or velocities")
	}
	if x := r.Extension; x != nil {
		if x.KeyLow < 0 || x.KeyLow > r.KeyLow || x.KeyHigh < r.KeyHigh || x.KeyHigh > 127 {
			return fmt.Errorf("the graph extension must contain the original MIDI range")
		}
		previous := -1
		for _, root := range x.Roots {
			if root <= previous || root < x.KeyLow || root > x.KeyHigh || root >= r.KeyLow && root <= r.KeyHigh {
				return fmt.Errorf("extended roots must increase within the new keys")
			}
			previous = root
		}
		if len(r.Velocities)+len(x.Velocities) > 8 {
			return fmt.Errorf("a graph soundpack can have at most eight recorded velocities")
		}
		previous = 0
		for _, v := range x.Velocities {
			if v <= previous || v > 127 || slices.Contains(r.Velocities, v) {
				return fmt.Errorf("extended velocities must increase and be new values from 1 to 127")
			}
			previous = v
		}
	}
	if len(r.PreviousDeclarations) != 0 {
		current := r.SHA256()
		for hash, declaration := range r.PreviousDeclarations {
			r.Declaration = declaration
			if !validGraphDeclaration(declaration) || hash == current || hash != r.SHA256() {
				return fmt.Errorf("an earlier graph declaration differs from its recipe hash")
			}
		}
	}
	return nil
}

func validGraphDeclaration(source string) bool {
	return len(source) <= 256<<10 && strings.TrimSpace(source) != ""
}

func (r GraphRecipe) contains(sample GraphSample) bool {
	root := sample.Note >= r.KeyLow && sample.Note <= r.KeyHigh &&
		(sample.Note == r.KeyHigh || (sample.Note-r.KeyLow)%r.KeyStep == 0)
	velocity := slices.Contains(r.Velocities, sample.Velocity)
	if x := r.Extension; x != nil {
		root = root || slices.Contains(x.Roots, sample.Note)
		velocity = velocity || slices.Contains(x.Velocities, sample.Velocity)
	}
	return root && velocity
}
