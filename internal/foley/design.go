// Package foley builds self-contained Cicada one-shot scores for game audio.
package foley

import (
	"fmt"

	"m31labs.dev/cicada/kernel/dsp/detmath"
)

type Design struct {
	Family   string `json:"family"`
	Material string `json:"material"`
	Seed     int    `json:"seed"`
	Pitch    int    `json:"pitch"`
	Length   int    `json:"length"`
	Texture  int    `json:"texture"`
	Spread   int    `json:"spread"`
}

type Family struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Material string `json:"material"`
}

var Families = []Family{
	{"cleat", "Cleat step", "turf"}, {"punt", "Leather punt", "leather"}, {"pads", "Pad collision", "polymer"},
	{"whistle", "Referee whistle", "polymer"}, {"flag", "Flag drop", "turf"}, {"chain", "Chain marker", "metal"},
	{"horn", "Stadium horn", "leather"}, {"score", "Score chime", "metal"}, {"crowd", "Crowd surge", "turf"},
}

type material struct{ ratio, ring, cutoff, grit float64 }

var Materials = []string{"turf", "leather", "polymer", "metal"}
var surfaces = map[string]material{
	"turf": {1.37, .68, .67, 1.35}, "leather": {1.82, 1, .85, .75},
	"polymer": {2.63, .89, 1.14, 1}, "metal": {2.76, 1.6, 1.32, .62},
}

type model struct {
	hz, decay, cutoff, hiss int
	gain                    float64
}

var models = map[string]model{
	"cleat": {110, 175, 3600, 95, .85}, "punt": {125, 250, 4200, 75, .46}, "pads": {154, 210, 6800, 55, .86},
	"whistle": {2720, 490, 8200, 120, .16}, "flag": {220, 135, 5200, 180, .9}, "chain": {780, 320, 8200, 92, .48},
	"horn": {185, 720, 3600, 160, .14}, "score": {880, 420, 7200, 45, .1}, "crowd": {190, 1190, 6200, 400, .85},
}

func Default(f Family) Design { return Design{f.ID, f.Material, 2112, 0, 100, 100, 45} }
func (d Design) Validate() error {
	if _, ok := models[d.Family]; !ok {
		return fmt.Errorf("unknown sound family %q", d.Family)
	}
	if _, ok := surfaces[d.Material]; !ok {
		return fmt.Errorf("unknown material %q", d.Material)
	}
	if d.Seed < 1 || d.Seed > 999999 || d.Pitch < -12 || d.Pitch > 12 || d.Length < 40 || d.Length > 150 || d.Texture < 0 || d.Texture > 200 || d.Spread < 0 || d.Spread > 100 {
		return fmt.Errorf("expected seed 1–999999, pitch −12…12, length 40–150, texture 0–200 and spread 0–100")
	}
	return nil
}

// Source assigns each take a stable sub-seed independent of the batch size.
func (d Design) Source(take int) (string, error) {
	if err := d.Validate(); err != nil {
		return "", err
	}
	if take < 1 || take > 16 {
		return "", fmt.Errorf("take must be 1–16")
	}
	m, s := models[d.Family], surfaces[d.Material]
	seed := d.Seed
	if d.Spread > 0 {
		seed += (take - 1) * 1000000
	}
	state := uint32(seed)
	vary := func(depth float64) float64 {
		state = state*1664525 + 1013904223
		unit := float64(state>>8)/8388608 - 1
		offset := float64(unit*depth) * float64(d.Spread) / 100
		return 1 + float64(offset)
	}
	hz := int(float64(m.hz) * detmath.Exp2(float64(d.Pitch)/12) * vary(.095))
	scale := float64(d.Length) / 100 * vary(.16)
	duration := min(1680, int(float64(m.decay)*scale))
	ring := min(1300, int(float64(duration)*s.ring))
	cut := min(15500, int(float64(m.cutoff)*s.cutoff*vary(.23)))
	hiss := int(float64(m.hiss) * scale * vary(.25))
	grit := m.gain * s.grit * float64(d.Texture) / 100
	attack := 1
	var body string
	switch d.Family {
	case "whistle":
		attack = 13
		body = `    let pea = lfo(19Hz, sine, note)
    let jet = base * exp2(pea * 0.018 - env(gate, 57ms) * 0.18)
    let tone = (sine(jet) + sine(jet * 1.075) * 0.43) * (0.68 + pea * 0.31)
    let sound = (tone + air * grit) * shape`
	case "horn":
		attack = 62
		body = `    let reed = base * exp2(lfo(4.6Hz, sine, note) * 0.004 - env(gate, 195ms) * 0.11)
    let chord = saw(reed) + saw(reed * 1.011) * 0.56 + saw(reed * 1.498) * 0.74
    let sound = (lowpass(chord, cutoff * 0.55) + air * grit) * shape`
	case "crowd":
		attack = max(60, duration/4)
		body = `    let rise = lfo(0.53Hz, sine, note)
    let voices = saw(base * exp2(rise * 0.16)) * 0.032 + saw(base * 1.31) * 0.018 + air * grit
    let chest = svf(highpass(voices, 310Hz), 700Hz * exp2(rise * 0.21), 0.71)
    let mouth = svf(highpass(voices, 790Hz), 1200Hz * exp2(rise * 0.12), 0.64)
    let shout = svf(highpass(voices, 1700Hz), 2500Hz, 0.58)
    let sound = (chest + mouth * 0.71 + shout * 0.35 + voices * 0.15) * shape`
	case "chain", "score":
		ratio := "1.5"
		if d.Family == "chain" {
			ratio = "1.413"
		}
		body = fmt.Sprintf(`    let clang = sine(base) + sine(base * overtone) * 0.44 + sine(base * 3.93) * 0.29
    let answer = sine(base * %s) * adsr(gate, %dms, tail, 0, 36ms)
    let sound = clang * env(gate, tail) + answer * 0.78 + grain`, ratio, duration/4)
	default:
		bend, weight := map[string]string{"cleat": "0.39", "punt": "1.45", "pads": "0.85", "flag": "0.18"}[d.Family], "0.64"
		if d.Family == "flag" {
			weight = "0.09"
		}
		body = fmt.Sprintf(`    let flex = base * exp2(env(gate, 64ms) * %s)
    let shell = sine(flex) + sine(flex * overtone) * 0.38
    let snap = highpass(air, 1050Hz) * env(gate, 19ms)
    let sound = shell * env(gate, tail) * %s + grain + snap * grit`, bend, weight)
	}
	return fmt.Sprintf(`cicada 2
title "IFF %s %02d"
tempo 120
key c major
seed %d

instrument foley {
  param base = %dHz
  param overtone = %.3f
  param tail = %dms
  param cutoff = %dHz
  param grit = %.4f
  voice mono {
    let air = highpass(lowpass(noise(), cutoff), 90Hz)
    let grain = air * env(gate, %dms) * grit
    let shape = adsr(gate, %dms, %dms, 0, 65ms)
%s
    out = highpass(sound, 32Hz) * adsr(gate, 1ms, 10ms, 1, 55ms) * 0.19
  }
}
track hit foley {
  out = sfx
}
pattern strike {
  1 - - - - - - - - - - - - - . .
}
scene play {
  hit = strike
}
song {
  play
}
`, d.Family, take, seed, hz, s.ratio, ring, cut, grit, hiss, attack, duration-attack, body), nil
}
