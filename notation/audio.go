package notation

import (
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/warp"
	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/kernel/voice/modal"
)

// Asset identifies immutable WAV bytes. Dimensions describe source frames,
// not interleaved samples. Params retain authored units and diagnostic positions.
type Asset struct {
	Root                               string // host-only library root; never part of the source path
	Name, Path, SHA256, Format, Source string
	Frames                             int64
	RateHz, Channels                   int
	Params                             []Param
	Position                           Position
}

// Clip is a half-open source-frame region; fades are measured in source frames.
type Clip struct {
	Name, Asset                                       string
	StartFrame, EndFrame, FadeInFrames, FadeOutFrames int64
	GainDB                                            float64
	// FadeInShape and FadeOutShape are "" (linear), "power" or "smooth".
	FadeInShape, FadeOutShape string
	// Reverse plays the region backwards.
	Reverse   bool
	Warp      string // clip-relative source:target frame pairs, including the exclusive end
	WarpGuide string // all members, including the guide, name the same clip
	Params    []Param
	Position  Position
}

// PlaybackFrames returns the region length after warping. Fades and
// placement offsets live on this clock, at the source sample rate.
func (c Clip) PlaybackFrames() int64 {
	frames := c.EndFrame - c.StartFrame
	if c.Warp != "" {
		if m, err := warp.Parse(c.Warp, frames); err == nil {
			return m.Duration()
		}
	}
	return frames
}

type Sampler struct {
	Name, Asset, Mode                   string
	Pack, SHA256                        string
	RootMIDI, Voices, Players           int
	PressureDepth, Independence, Breath float64
	// Optional amplitude envelope overrides for a pack sampler. Times are
	// milliseconds, sustain is 0..1. Nil keeps the pack manifest's value.
	// Release alone is also allowed on a single-asset sampler.
	AttackMS, DecayMS, Sustain, ReleaseMS *float64
	Params                                []Param
	Position                              Position
}

func audioDiagnostic(code, expected, actual string, p Position) Diagnostic {
	return Diagnostic{Code: code, Severity: "error", Message: fmt.Sprintf("expected %s; actual %s", expected, actual), Position: p, Expected: expected, Found: actual}
}

// AudioReferenceMessage includes a deterministic spelling suggestion.
func AudioReferenceMessage(kind, actual string, names []string) string {
	sort.Strings(names)
	message := fmt.Sprintf("expected declared %s; actual %q", kind, actual)
	best, distance := "", 3
	for _, name := range names {
		d := editDistance(actual, name)
		if d < distance {
			best, distance = name, d
		}
	}
	if best != "" {
		message += "; did you mean " + strconv.Quote(best) + "?"
	}
	return message
}
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for i := range row {
		row[i] = i
	}
	for i := range a {
		prev := row[0]
		row[0] = i + 1
		for j := range b {
			old := row[j+1]
			cost := 0
			if a[i] != b[j] {
				cost = 1
			}
			row[j+1] = min(row[j]+1, row[j+1]+1, prev+cost)
			prev = old
		}
	}
	return row[len(b)]
}

// SourceFrames accepts exact frames, seconds, or milliseconds. Fractional
// source frames are errors rather than implicit rounding.
func SourceFrames(value string, rate int) (int64, error) {
	multiplier := int64(1)
	number := ""
	switch {
	case strings.HasSuffix(value, "frames"):
		number = strings.TrimSuffix(value, "frames")
	case strings.HasSuffix(value, "ms"):
		number = strings.TrimSuffix(value, "ms")
		multiplier = int64(rate)
	case strings.HasSuffix(value, "s"):
		number = strings.TrimSuffix(value, "s")
		multiplier = int64(rate)
	default:
		return 0, fmt.Errorf("expected frames, s, or ms; actual %q", value)
	}
	r, ok := new(big.Rat).SetString(number)
	if !ok || rate <= 0 {
		return 0, fmt.Errorf("invalid duration %q", value)
	}
	r.Mul(r, big.NewRat(multiplier, 1))
	if strings.HasSuffix(value, "ms") {
		r.Quo(r, big.NewRat(1000, 1))
	}
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, fmt.Errorf("expected exact integer source frames; actual %q", value)
	}
	return r.Num().Int64(), nil
}

func ValidAssetPath(path string) bool {
	// Reject Windows absolute paths too, so projects stay portable.
	return path != "" && filepath.IsLocal(path) && !strings.ContainsAny(path, "\\:\x00")
}
func ValidSHA256(hash string) bool {
	bytes, err := hex.DecodeString(hash)
	return err == nil && len(bytes) == 32 && hash == strings.ToLower(hash)
}

// Resolve the guide once, after every clip has its trim and direction.
// Only the guide stores pins in a score. The semantic project carries the
// resulting map on every member so offset and fade validation stay local.
func resolveWarpGroups(clips []Clip, assets map[string]Asset, add func(string, string, string, Position)) {
	type group struct {
		guide *Clip
		size  int
	}
	var groups map[string]group
	for i := range clips {
		c := &clips[i]
		if c.WarpGuide == "" {
			continue
		}
		if groups == nil {
			groups = make(map[string]group)
		}
		g := groups[c.WarpGuide]
		g.size++
		if c.Name == c.WarpGuide {
			g.guide = c
		}
		groups[c.WarpGuide] = g
	}
	if len(groups) == 0 {
		return
	}
	for i := range clips {
		c := &clips[i]
		if c.WarpGuide == "" {
			continue
		}
		g := groups[c.WarpGuide]
		guide := g.guide
		pos := audioFieldPosition(c.Params, "warp_guide", c.Position)
		switch {
		case guide == nil:
			add("CICADA-CLIP-RANGE", "a guide clip that names itself in warp_guide", c.WarpGuide, pos)
		case c == guide:
			if g.size < 2 || g.size > limits.NativeMaxTracks {
				add("CICADA-CLIP-RANGE", fmt.Sprintf("2 to %d aligned clips sharing a warp guide", limits.NativeMaxTracks), fmt.Sprintf("%s has %d", c.Name, g.size), pos)
			}
			if c.Warp == "" {
				add("CICADA-CLIP-RANGE", "a warp map on the guide", c.Name, pos)
			}
		case c.EndFrame-c.StartFrame != guide.EndFrame-guide.StartFrame:
			add("CICADA-CLIP-RANGE", "the same trimmed length as warp guide "+guide.Name, c.Name, pos)
		case c.Reverse != guide.Reverse:
			add("CICADA-CLIP-RANGE", "the same playback direction as warp guide "+guide.Name, c.Name, pos)
		case assets[c.Asset].RateHz != assets[guide.Asset].RateHz:
			add("CICADA-CLIP-RANGE", "the same sample rate as warp guide "+guide.Name, c.Name, pos)
		case c.Warp != "" && (c.Params != nil || c.Warp != guide.Warp):
			add("CICADA-CLIP-RANGE", "one shared map on warp guide "+guide.Name, c.Name, audioFieldPosition(c.Params, "warp", pos))
		default:
			c.Warp = guide.Warp
		}
	}
}

func resolveAudio(s *Score) ([]Asset, []Clip, []Sampler, []Diagnostic) {
	var ds []Diagnostic
	add := func(code, expected, actual string, p Position) {
		ds = append(ds, audioDiagnostic(code, expected, actual, p))
	}
	fields := func(params []Param, required, allowed []string, code string, position Position) map[string]Param {
		result := map[string]Param{}
		for _, p := range params {
			if _, exists := result[p.Name]; exists {
				add("CICADA-DUPLICATE", "one "+p.Name+" field", "duplicate", p.Position)
			}
			known := false
			for _, name := range allowed {
				known = known || name == p.Name
			}
			if !known {
				ds = append(ds, Diagnostic{Code: code, Severity: "error", Message: AudioReferenceMessage("field", p.Name, append([]string(nil), allowed...)), Position: p.Position})
			}
			result[p.Name] = p
		}
		for _, name := range required {
			if _, ok := result[name]; !ok {
				add(code, name+" field", "missing", position)
				result[name] = Param{Name: name, Value: "<missing>", Position: position, ValuePosition: position}
			}
		}
		return result
	}
	integer := func(p Param, low, high int64, code string) int64 {
		value, err := strconv.ParseInt(p.Value, 10, 64)
		if err != nil || value < low || value > high {
			add(code, fmt.Sprintf("integer %d..%d", low, high), strconv.Quote(p.Value), p.ValuePosition)
		}
		return value
	}
	assets := slices.Grow([]Asset(nil), len(s.Assets))
	table := make(map[string]Asset, len(s.Assets))
	names := make([]string, 0, len(s.Assets))
	type declarationName struct{ kind, name string }
	seen := make(map[declarationName]bool, len(s.Assets)+len(s.Clips)+len(s.Samplers))
	declaration := func(kind, name string, p Position) {
		if s.Version != 2 {
			add("CICADA-VERSION", "edition 2 for "+kind, strconv.Itoa(s.Version), p)
		}
		if len(name) == 0 || len(name) > 64 {
			add("CICADA-LIMIT", "identifier 1..64 bytes", strconv.Quote(name), p)
		}
		key := declarationName{kind, name}
		if seen[key] {
			add("CICADA-DUPLICATE", "unique "+kind+" name", strconv.Quote(name), p)
		}
		seen[key] = true
	}
	for _, a := range s.Assets {
		declaration("asset", a.Name, a.Position)
		if a.Params != nil {
			f := fields(a.Params, []string{"sha256", "format", "frames", "rate", "channels"}, []string{"sha256", "format", "frames", "rate", "channels", "source"}, "CICADA-ASSET-FORMAT", a.Position)
			a.SHA256, _ = strconv.Unquote(f["sha256"].Value)
			a.Format = f["format"].Value
			a.Source = f["source"].Value
			a.Frames = integer(f["frames"], 1, 1<<53-1, "CICADA-ASSET-FORMAT")
			a.Channels = int(integer(f["channels"], 1, 2, "CICADA-ASSET-FORMAT"))
			value := f["rate"].Value
			a.RateHz = 0
			if strings.HasSuffix(value, "Hz") {
				rate, err := strconv.ParseInt(strings.TrimSuffix(value, "Hz"), 10, 32)
				if err == nil {
					a.RateHz = int(rate)
				}
			}
			if a.RateHz < 8000 || a.RateHz > 384000 {
				add("CICADA-ASSET-FORMAT", "integer 8000..384000Hz", strconv.Quote(value), f["rate"].ValuePosition)
			}
		}
		if !ValidSHA256(a.SHA256) {
			add("CICADA-ASSET-HASH", "64 lowercase SHA-256 hex digits", strconv.Quote(a.SHA256), audioFieldPosition(a.Params, "sha256", a.Position))
		}
		if !ValidAssetPath(a.Path) {
			add("CICADA-ASSET-PATH", "project-relative path inside project", strconv.Quote(a.Path), a.Position)
		}
		if a.Format != "wav" {
			add("CICADA-ASSET-FORMAT", "wav (PCM 16/24/32 or float32)", strconv.Quote(a.Format), audioFieldPosition(a.Params, "format", a.Position))
		}
		if a.Frames < 1 || a.Frames > 1<<53-1 || a.Channels < 1 || a.Channels > 2 || a.RateHz < 8000 || a.RateHz > 384000 {
			add("CICADA-ASSET-FORMAT", "positive frames, 1..2 channels, 8000..384000Hz", fmt.Sprintf("frames=%d channels=%d rate=%dHz", a.Frames, a.Channels, a.RateHz), a.Position)
		}
		if a.Source != "" && a.Source != "recorded" && a.Source != "imported" && a.Source != "generated" {
			add("CICADA-ASSET-FORMAT", "source recorded, imported, or generated", a.Source, a.Position)
		}
		assets = append(assets, a)
		table[a.Name] = a
		names = append(names, a.Name)
	}
	reference := func(name string, p Position) (Asset, bool) {
		a, ok := table[name]
		if !ok {
			ds = append(ds, Diagnostic{Code: "CICADA-REFERENCE", Severity: "error", Message: AudioReferenceMessage("asset", name, append([]string(nil), names...)), Position: p})
		}
		return a, ok
	}
	// Duplicates in an unfinished score still produce one diagnostic per
	// matching pattern, in the same order as the clip declarations.
	var patternCounts map[string]int
	if len(s.Clips) > 0 && len(s.Patterns) > 0 {
		patternCounts = make(map[string]int, len(s.Patterns))
		for i := range s.Patterns {
			patternCounts[s.Patterns[i].Name]++
		}
	}
	clips := slices.Grow([]Clip(nil), len(s.Clips))
	for _, c := range s.Clips {
		declaration("clip", c.Name, c.Position)
		if c.Name == "off" || c.Name == "keep" || c.Name == "stop" {
			add("CICADA-DUPLICATE", "unreserved clip name", c.Name, c.Position)
		}
		for range patternCounts[c.Name] {
			add("CICADA-DUPLICATE", "distinct clip and pattern names", c.Name, c.Position)
		}
		a, ok := reference(c.Asset, c.Position)
		if c.Params != nil {
			f := fields(c.Params, nil, []string{"start", "end", "gain", "fade_in", "fade_out", "fade_in_shape", "fade_out_shape", "reverse", "warp", "warp_guide"}, "CICADA-CLIP-RANGE", c.Position)
			c.EndFrame = a.Frames
			for _, field := range []struct {
				name   string
				target *int64
			}{{"start", &c.StartFrame}, {"end", &c.EndFrame}, {"fade_in", &c.FadeInFrames}, {"fade_out", &c.FadeOutFrames}} {
				if p, exists := f[field.name]; exists && ok {
					value, err := SourceFrames(p.Value, a.RateHz)
					*field.target = value
					if err != nil {
						add("CICADA-CLIP-RANGE", "exact source frames in frames, s, or ms", strconv.Quote(p.Value), p.ValuePosition)
					}
				}
			}
			if p, exists := f["gain"]; exists {
				value, err := strconv.ParseFloat(strings.TrimSuffix(p.Value, "dB"), 64)
				c.GainDB = value
				if err != nil || !strings.HasSuffix(p.Value, "dB") {
					add("CICADA-CLIP-RANGE", "gain -60..24dB", p.Value, p.ValuePosition)
				}
			}
			for _, field := range []struct {
				name   string
				target *string
			}{{"fade_in_shape", &c.FadeInShape}, {"fade_out_shape", &c.FadeOutShape}} {
				if p, exists := f[field.name]; exists {
					switch p.Value {
					case "linear":
					case "power", "smooth":
						*field.target = p.Value
					default:
						add("CICADA-CLIP-RANGE", field.name+" linear, power, or smooth", strconv.Quote(p.Value), p.ValuePosition)
					}
				}
			}
			c.Warp, c.WarpGuide = "", ""
			if p, exists := f["warp_guide"]; exists {
				text, err := strconv.Unquote(p.Value)
				if err != nil || text == "" {
					add("CICADA-CLIP-RANGE", "a quoted warp guide clip name", p.Value, p.ValuePosition)
				} else {
					c.WarpGuide = text
				}
			}
			if p, exists := f["warp"]; exists {
				text, err := strconv.Unquote(p.Value)
				if err != nil || text == "" {
					add("CICADA-CLIP-RANGE", "a quoted warp map such as \"48000:60000\"", p.Value, p.ValuePosition)
				} else {
					c.Warp = text
				}
			}
			if p, exists := f["reverse"]; exists {
				switch p.Value {
				case "on":
					c.Reverse = true
				case "off":
				default:
					add("CICADA-CLIP-RANGE", "reverse on or off", strconv.Quote(p.Value), p.ValuePosition)
				}
			}
		}
		clips = append(clips, c)
	}
	resolveWarpGroups(clips, table, add)
	for _, c := range clips {
		a, ok := table[c.Asset]
		duration := c.EndFrame - c.StartFrame
		if ok && c.Warp != "" {
			if m, err := warp.Parse(c.Warp, duration); err != nil {
				add("CICADA-CLIP-RANGE", err.Error(), c.Name, audioFieldPosition(c.Params, "warp", c.Position))
			} else if a.RateHz > 192000 {
				add("CICADA-CLIP-RANGE", "warp rate up to 192000Hz", c.Name, c.Position)
			} else {
				duration = m.Duration()
			}
		}
		if ok && (c.StartFrame < 0 || c.EndFrame <= c.StartFrame || c.EndFrame > a.Frames || c.FadeInFrames < 0 || c.FadeOutFrames < 0 || c.FadeInFrames > duration || c.FadeOutFrames > duration || !finiteMixerNumber(c.GainDB) || c.GainDB < -60 || c.GainDB > 24) {
			add("CICADA-CLIP-RANGE", fmt.Sprintf("0 <= start < end <= %dframes; fades <= region; gain -60..24dB", a.Frames), fmt.Sprintf("[%d,%d) fades=%d,%d gain=%gdB", c.StartFrame, c.EndFrame, c.FadeInFrames, c.FadeOutFrames, c.GainDB), c.Position)
		}
		for _, shape := range []string{c.FadeInShape, c.FadeOutShape} {
			if shape != "" && shape != "power" && shape != "smooth" {
				add("CICADA-CLIP-RANGE", "fade shape linear, power, or smooth", strconv.Quote(shape), c.Position)
			}
		}
	}
	samplers := slices.Grow([]Sampler(nil), len(s.Samplers))
	for _, sampler := range s.Samplers {
		declaration("sampler", sampler.Name, sampler.Position)
		if sampler.Params != nil {
			required := []string{"asset", "root", "mode", "voices"}
			for _, p := range sampler.Params {
				if p.Name == "pack" {
					required = []string{"pack", "sha256", "root", "voices"}
					break
				}
			}
			f := fields(sampler.Params, required, []string{"asset", "root", "mode", "voices", "players", "pressure_depth", "independence", "breath", "pack", "sha256", "attack", "decay", "sustain", "release"}, "CICADA-SAMPLER-PARAM", sampler.Position)
			sampler.Pack, _ = strconv.Unquote(f["pack"].Value)
			sampler.SHA256, _ = strconv.Unquote(f["sha256"].Value)
			sampler.Asset = f["asset"].Value
			sampler.Mode = f["mode"].Value
			if sampler.Pack != "" && sampler.Mode == "" {
				sampler.Mode = "oneshot"
			}
			sampler.Voices = int(integer(f["voices"], 1, 32, "CICADA-SAMPLER-PARAM"))
			sampler.Players = 0
			if players, ok := f["players"]; ok {
				sampler.Players = int(integer(players, 1, 16, "CICADA-SAMPLER-PARAM"))
			}
			for _, control := range []struct {
				key   string
				value *float64
			}{{"pressure_depth", &sampler.PressureDepth}, {"independence", &sampler.Independence}, {"breath", &sampler.Breath}} {
				*control.value = 0
				if param, ok := f[control.key]; ok {
					value, err := strconv.ParseFloat(param.Value, 64)
					if err != nil || !(value >= 0 && value <= 1) || sampler.Pack == "" {
						add("CICADA-SAMPLER-PARAM", control.key+" from 0 to 1 on a recorded pack", param.Value, param.ValuePosition)
						continue
					}
					*control.value = value
				}
			}
			sampler.AttackMS, sampler.DecayMS, sampler.Sustain, sampler.ReleaseMS = nil, nil, nil, nil
			for _, env := range []struct {
				name string
				dst  **float64
				time bool
			}{{"attack", &sampler.AttackMS, true}, {"decay", &sampler.DecayMS, true}, {"sustain", &sampler.Sustain, false}, {"release", &sampler.ReleaseMS, true}} {
				if p, exists := f[env.name]; exists {
					v, err := parseEnvelopeValue(p.Value, env.time)
					if err != nil {
						add("CICADA-SAMPLER-PARAM", envelopeExpectation(env.name), strconv.Quote(p.Value), p.ValuePosition)
						continue
					}
					*env.dst = &v
				}
			}
			sampler.RootMIDI = -1
			root := f["root"].Value
			if len(root) >= 2 && len(root) <= 3 && root[0] >= 'a' && root[0] <= 'g' && root[len(root)-1] >= '0' && root[len(root)-1] <= '6' {
				pitch := map[byte]int{'c': 0, 'd': 2, 'e': 4, 'f': 5, 'g': 7, 'a': 9, 'b': 11}[root[0]]
				if len(root) == 3 {
					if root[1] == '#' {
						pitch++
					} else if root[1] == 'b' {
						pitch--
					} else {
						pitch = -1000
					}
				}
				sampler.RootMIDI = 12*(int(root[len(root)-1]-'0')+1) + pitch
			}
		}
		if sampler.Pack != "" {
			if sampler.Asset != "" || sampler.Mode != "oneshot" || !ValidAssetPath(sampler.Pack) || !strings.HasSuffix(sampler.Pack, ".json") || !ValidSHA256(sampler.SHA256) {
				add("CICADA-SAMPLER-PACK", "relative JSON pack, SHA-256 pin, no asset or loop mode", sampler.Pack, sampler.Position)
			}
		} else {
			reference(sampler.Asset, audioFieldPosition(sampler.Params, "asset", sampler.Position))
			if sampler.SHA256 != "" {
				add("CICADA-SAMPLER-PACK", "pack with hash pin", sampler.SHA256, sampler.Position)
			}
		}
		if sampler.Players < 0 || sampler.Players > 16 || sampler.Players > sampler.Voices || sampler.Players != 0 && sampler.Pack == "" {
			add("CICADA-SAMPLER-PARAM", "1 to 16 players on a pack sampler with at least one voice per player", fmt.Sprintf("%d players, %d voices", sampler.Players, sampler.Voices), audioFieldPosition(sampler.Params, "players", sampler.Position))
		}
		if sampler.Params == nil {
			for _, x := range [...]float64{sampler.PressureDepth, sampler.Independence, sampler.Breath} {
				if !(x >= 0 && x <= 1) || x != 0 && sampler.Pack == "" {
					add("CICADA-SAMPLER-PARAM", "phrasing from 0 to 1 on a recorded pack", fmt.Sprint(x), sampler.Position)
				}
			}
		}
		if sampler.Independence != 0 && sampler.Players < 2 {
			add("CICADA-SAMPLER-PARAM", "independence needs at least two players", fmt.Sprintf("%d players", sampler.Players), audioFieldPosition(sampler.Params, "independence", sampler.Position))
		}
		if sampler.RootMIDI < 12 || sampler.RootMIDI > 95 || sampler.Mode != "oneshot" && sampler.Mode != "loop" || sampler.Voices < 1 || sampler.Voices > 32 {
			add("CICADA-SAMPLER-PARAM", "absolute root c0..b6, mode oneshot or loop, voices 1..32", fmt.Sprintf("root MIDI=%d mode=%q voices=%d", sampler.RootMIDI, sampler.Mode, sampler.Voices), sampler.Position)
		}
		if sampler.AttackMS != nil || sampler.DecayMS != nil || sampler.Sustain != nil || sampler.ReleaseMS != nil {
			if sampler.Pack == "" && (sampler.AttackMS != nil || sampler.DecayMS != nil || sampler.Sustain != nil) {
				add("CICADA-SAMPLER-PARAM", "attack, decay and sustain only with pack; release alone is allowed on a single-asset sampler", "attack, decay or sustain on single-asset sampler", sampler.Position)
			}
			for _, env := range []struct {
				name string
				v    *float64
			}{{"attack", sampler.AttackMS}, {"decay", sampler.DecayMS}, {"sustain", sampler.Sustain}, {"release", sampler.ReleaseMS}} {
				if env.v != nil && !validEnvelope(env.name, *env.v) {
					add("CICADA-SAMPLER-PARAM", envelopeExpectation(env.name), strconv.FormatFloat(*env.v, 'g', -1, 64), audioFieldPosition(sampler.Params, env.name, sampler.Position))
				}
			}
		}
		for _, inst := range s.Instruments {
			if inst.Name == sampler.Name {
				add("CICADA-DUPLICATE", "unique instrument name", sampler.Name, sampler.Position)
			}
		}
		for _, kit := range s.Kits {
			if kit.Name == sampler.Name {
				add("CICADA-DUPLICATE", "unique instrument name", sampler.Name, sampler.Position)
			}
		}
		// Instrument and kit names reserve the model_ profiles too. A sampler
		// that took one would be built as a sampler, not as a modal track.
		_, isModal := modal.ParseTrackKind(sampler.Name)
		if isModal || sampler.Name == "acid" || sampler.Name == "drums" || sampler.Name == "guitar" || sampler.Name == "wavetable" || sampler.Name == "granular" || sampler.Name == "audio" {
			add("CICADA-DUPLICATE", "unreserved sampler name", sampler.Name, sampler.Position)
		}
		samplers = append(samplers, sampler)
	}
	return assets, clips, samplers, ds
}
func sameOptional(a, b *float64) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// ValidEnvelope reports whether a pack sampler envelope override is in range.
// Names are attack, decay, sustain and release; times are milliseconds.
func validEnvelope(name string, v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return false
	}
	switch name {
	case "attack":
		return v >= 0 && v <= 5000
	case "decay":
		return v >= 0 && v <= 10000
	case "sustain":
		return v >= 0 && v <= 1
	case "release":
		return v >= 1 && v <= 10000
	}
	return false
}

func envelopeExpectation(name string) string {
	switch name {
	case "attack":
		return "attack 0ms..5s"
	case "decay":
		return "decay 0ms..10s"
	case "sustain":
		return "sustain 0..1 without a unit"
	}
	return "release 1ms..10s"
}

func parseEnvelopeValue(text string, timed bool) (float64, error) {
	scale, number := 1.0, text
	if timed {
		switch {
		case strings.HasSuffix(text, "ms"):
			number = strings.TrimSuffix(text, "ms")
		case strings.HasSuffix(text, "s"):
			number, scale = strings.TrimSuffix(text, "s"), 1000
		default:
			return 0, fmt.Errorf("expected ms or s")
		}
	}
	v, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return 0, err
	}
	return v * scale, nil
}

func audioFieldPosition(params []Param, name string, fallback Position) Position {
	for _, p := range params {
		if p.Name == name {
			return p.ValuePosition
		}
	}
	return fallback
}

// ValidateAudio checks the audio portion of a typed score without requiring
// note tracks or a song. Source spellings and typed values must agree.
func ValidateAudio(s *Score) []Diagnostic {
	if s == nil {
		return nil
	}
	_, _, ds := validateAudio(s)
	return ds
}

// Keep resolved declarations for the placement checks in Validate. Their
// gain, offset and warp calculations must use exactly the same source data.
func validateAudio(s *Score) ([]Asset, []Clip, []Diagnostic) {
	assets, clips, samplers, ds := resolveAudio(s)
	for i, a := range s.Assets {
		v := assets[i]
		if a.SHA256 != v.SHA256 || a.Format != v.Format || a.Source != v.Source || a.Frames != v.Frames || a.RateHz != v.RateHz || a.Channels != v.Channels {
			ds = append(ds, audioDiagnostic("CICADA-ASSET-FORMAT", fmt.Sprintf("source fields hash=%s format=%s frames=%d rate=%d channels=%d", v.SHA256, v.Format, v.Frames, v.RateHz, v.Channels), fmt.Sprintf("typed fields hash=%s format=%s frames=%d rate=%d channels=%d", a.SHA256, a.Format, a.Frames, a.RateHz, a.Channels), a.Position))
		}
	}
	for i, c := range s.Clips {
		v := clips[i]
		if c.StartFrame != v.StartFrame || c.EndFrame != v.EndFrame || c.GainDB != v.GainDB || c.FadeInFrames != v.FadeInFrames || c.FadeOutFrames != v.FadeOutFrames || c.FadeInShape != v.FadeInShape || c.FadeOutShape != v.FadeOutShape || c.Reverse != v.Reverse || c.Warp != v.Warp || c.WarpGuide != v.WarpGuide {
			ds = append(ds, audioDiagnostic("CICADA-CLIP-RANGE", fmt.Sprintf("source region [%d,%d) fades=%d,%d gain=%gdB shapes=%q,%q reverse=%t", v.StartFrame, v.EndFrame, v.FadeInFrames, v.FadeOutFrames, v.GainDB, v.FadeInShape, v.FadeOutShape, v.Reverse), fmt.Sprintf("typed region [%d,%d) fades=%d,%d gain=%gdB shapes=%q,%q reverse=%t", c.StartFrame, c.EndFrame, c.FadeInFrames, c.FadeOutFrames, c.GainDB, c.FadeInShape, c.FadeOutShape, c.Reverse), c.Position))
		}
	}
	for i, v := range s.Samplers {
		resolved := samplers[i]
		if v.Pack != resolved.Pack || v.SHA256 != resolved.SHA256 || v.Asset != resolved.Asset || v.RootMIDI != resolved.RootMIDI || v.Mode != resolved.Mode || v.Voices != resolved.Voices || v.Players != resolved.Players || v.PressureDepth != resolved.PressureDepth || v.Independence != resolved.Independence || v.Breath != resolved.Breath || !sameOptional(v.AttackMS, resolved.AttackMS) || !sameOptional(v.DecayMS, resolved.DecayMS) || !sameOptional(v.Sustain, resolved.Sustain) || !sameOptional(v.ReleaseMS, resolved.ReleaseMS) {
			ds = append(ds, audioDiagnostic("CICADA-SAMPLER-PARAM", fmt.Sprintf("source asset=%s root=%d mode=%s voices=%d", resolved.Asset, resolved.RootMIDI, resolved.Mode, resolved.Voices), fmt.Sprintf("typed asset=%s root=%d mode=%s voices=%d", v.Asset, v.RootMIDI, v.Mode, v.Voices), v.Position))
		}
	}
	return assets, clips, ds
}
