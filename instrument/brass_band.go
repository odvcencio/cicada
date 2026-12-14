package instrument

import (
	"fmt"

	"m31labs.dev/cicada/kernel/graph"
)

// Brass band fallback recipes.
//
// These are authored DSP-graph recipes built only from shipped
// kernel/graph primitives (saw, pulse, comb, tanh/svf via the shared
// brass_edge expansion, the shared formant expansion, adsr, mix and
// lowpass/highpass). They add no new kernel op, so they add 0 bytes to
// the core cicada-kernel.wasm: the deterministic kernel/voice/brass
// model is the primary path, and these graphs are the portable
// fallback an agent or Studio can copy verbatim into a score.
//
// In every recipe the brilliance edge is a separate adsr whose attack
// is the edge_rise parameter (25..90 ms): like the kernel voice, the
// edge opening changes spectrum over that time without being the
// amplitude envelope (the amp adsr has its own fixed attack).

func brassBandBody(brightness, formantHz, resonance, edgeRiseMS, boreFeedback, bellLP string) string {
	return `  param blow = 0.6
  param edge_open = 0.7
  param edge_rise = ` + edgeRiseMS + `
  param brightness = ` + brightness + `
  param resonance = ` + resonance + `
  param attack = 6ms
  param decay = 420ms
  param sustain = 0.8
  param release = 180ms
  voice mono {
    let tone = saw(pitch) * 0.65 + pulse(pitch * 1.005, 0.42) * 0.35
    let bore = comb(tone, 1 / pitch, ` + boreFeedback + `, 0.2)
    let amp = adsr(gate, attack, decay, sustain, release)
    let edge_env = adsr(gate, edge_rise, 600ms, edge_open, 200ms)
    let driven = brass_edge(bore, blow, edge_env)
    let shaped = formant(driven, ` + formantHz + `, resonance)
    let bright = formant(shaped, brightness, resonance)
    let bell = lowpass(bright, ` + bellLP + `)
    out = bell * amp * (0.35 + blow * 0.4 + velocity * 0.25) * 0.08
  }
`
}

// brassBandPatch builds the authored patch for a band profile. The
// body is embedded as a Patch so its Source() validation (name
// safety) is reused, exactly like the built-in patch library.
func brassBandPatch(id, name, description string, body string) Patch {
	return Patch{ID: id, Name: name, Description: description, Mode: "mono", body: body}
}

func trumpetPatch() Patch {
	return brassBandPatch("brass-trumpet", "Trumpet", "Marching trumpet: bright bore comb, fast 35 ms edge opening, high bell formant.",
		brassBandBody("2600Hz", "2900Hz", "0.20", "35ms", "0.38", "9500Hz"))
}

func mellophonePatch() Patch {
	return brassBandPatch("brass-mellophone", "Mellophone", "Marching mellophone: rounder bore, 45 ms edge opening, mid bell formant.",
		brassBandBody("1900Hz", "2100Hz", "0.18", "45ms", "0.40", "6500Hz"))
}

func trombonePatch() Patch {
	return brassBandPatch("brass-trombone", "Trombone", "Marching trombone: longer bore, 58 ms edge opening, low bell formant.",
		brassBandBody("1400Hz", "1600Hz", "0.16", "58ms", "0.43", "4600Hz"))
}

func sousaphonePatch() Patch {
	return brassBandPatch("brass-sousaphone", "Sousaphone", "Sousaphone: longest bore, slowest 72 ms edge opening, darkest bell.",
		brassBandBody("900Hz", "1050Hz", "0.14", "72ms", "0.46", "3000Hz"))
}

// BandBrassPatches returns the four authored band-brass patches in
// trumpet, mellophone, trombone, sousaphone order.
func BandBrassPatches() []Patch {
	return []Patch{trumpetPatch(), mellophonePatch(), trombonePatch(), sousaphonePatch()}
}

func bandBrassPatchFor(profile string) (Patch, error) {
	switch profile {
	case "trumpet":
		return trumpetPatch(), nil
	case "mellophone":
		return mellophonePatch(), nil
	case "trombone":
		return trombonePatch(), nil
	case "sousaphone":
		return sousaphonePatch(), nil
	default:
		return Patch{}, fmt.Errorf("unknown band brass profile %q: want trumpet, mellophone, trombone or sousaphone", profile)
	}
}

// TrumpetRecipe returns the full authored trumpet instrument declaration.
func TrumpetRecipe() string {
	s, _ := trumpetPatch().Source("trumpet")
	return s
}

// MellophoneRecipe returns the full authored mellophone declaration.
func MellophoneRecipe() string {
	s, _ := mellophonePatch().Source("mellophone")
	return s
}

// TromboneRecipe returns the full authored trombone declaration.
func TromboneRecipe() string {
	s, _ := trombonePatch().Source("trombone")
	return s
}

// SousaphoneRecipe returns the full authored sousaphone declaration.
func SousaphoneRecipe() string {
	s, _ := sousaphonePatch().Source("sousaphone")
	return s
}

// BandBrassRecipe returns the authored instrument declaration for a
// band profile ("trumpet", "mellophone", "trombone" or "sousaphone"),
// named after the profile.
func BandBrassRecipe(profile string) (string, error) {
	patch, err := bandBrassPatchFor(profile)
	if err != nil {
		return "", err
	}
	return patch.Source(profile)
}

// BandBrassSource returns the authored declaration for a profile under
// a caller-chosen (validated) instrument name.
func BandBrassSource(profile, name string) (string, error) {
	patch, err := bandBrassPatchFor(profile)
	if err != nil {
		return "", err
	}
	return patch.Source(name)
}

// CompileBandBrassRecipe compiles and lowers a band profile through
// instrument -> kernel/graph, returning the checked instrument
// program and the lowered kernel graph. It uses only shipped graph
// primitives, so the lowered program needs no new wasm bytes.
func CompileBandBrassRecipe(profile string) (*Program, graph.Program, error) {
	source, err := BandBrassRecipe(profile)
	if err != nil {
		return nil, graph.Program{}, err
	}
	definition, err := ParseDeclaration(source)
	if err != nil {
		return nil, graph.Program{}, err
	}
	program, ds := Compile(definition)
	for _, d := range ds {
		if d.Severity == "error" {
			return nil, graph.Program{}, fmt.Errorf("band brass %s: %s", profile, d.Message)
		}
	}
	if program == nil {
		return nil, graph.Program{}, fmt.Errorf("band brass %s: empty program", profile)
	}
	lowered, err := Lower(program, nil)
	if err != nil {
		return nil, graph.Program{}, err
	}
	return program, lowered, nil
}

// RenderBandBrassRecipe compiles a band profile and renders a short
// held note (middle C, velocity byte 100) through kernel/graph, returning the
// samples. This is the end-to-end fallback proof: authored source ->
// instrument program -> kernel graph -> audio, with no new kernel op.
func RenderBandBrassRecipe(profile string, sampleRate int) ([]float32, error) {
	_, lowered, err := CompileBandBrassRecipe(profile)
	if err != nil {
		return nil, err
	}
	if sampleRate <= 0 {
		sampleRate = 48000
	}
	voice, err := graph.NewVoice(lowered, sampleRate)
	if err != nil {
		return nil, err
	}
	frames := sampleRate / 4 // 250 ms
	out := make([]float32, frames)
	voice.NoteOn(60, 100, false)
	for i := range out {
		out[i] = voice.Next()
	}
	voice.NoteOff()
	return out, nil
}
