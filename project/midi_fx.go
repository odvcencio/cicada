package project

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"m31labs.dev/cicada/kernel/expression"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/notation"
)

// MIDIFXConfig holds resolved pattern-level MIDI FX Rack attributes.
type MIDIFXConfig struct {
	Arp          string
	ArpRate      string
	ArpRateTicks int64
	ArpOctaves   int
	ArpGate      int
	Chord        string
	ScaleLock    string
	Strum        string
	StrumTicks   int64
}

// Active reports whether any MIDI FX stage modifies the pattern output.
func (c MIDIFXConfig) Active() bool {
	return (c.Arp != "" && c.Arp != "off") ||
		(c.Chord != "" && c.Chord != "off") ||
		(c.ScaleLock != "" && c.ScaleLock != "off") ||
		c.StrumTicks != 0
}

// DefaultMIDIFX returns the default bypassed MIDI FX configuration.
func DefaultMIDIFX() MIDIFXConfig {
	return MIDIFXConfig{
		Arp:          "off",
		ArpRate:      "1/16",
		ArpRateTicks: seq.TicksPerStep,
		ArpOctaves:   1,
		ArpGate:      80,
		Chord:        "off",
		ScaleLock:    "off",
	}
}

// ParseMIDIFX parses pattern attributes into a validated MIDIFXConfig.
func ParseMIDIFX(attrs []notation.Param, tempoMilli int64) (MIDIFXConfig, error) {
	cfg := DefaultMIDIFX()
	if tempoMilli <= 0 {
		tempoMilli = 130_000
	}
	for _, a := range attrs {
		switch a.Name {
		case "arp":
			if !notation.IsValidPatternArpMode(a.Value) {
				return cfg, fmt.Errorf("invalid arp %q", a.Value)
			}
			cfg.Arp = a.Value
		case "arp_rate":
			ticks, err := notation.GridTicks(a.Value)
			if err != nil {
				return cfg, err
			}
			cfg.ArpRate = a.Value
			cfg.ArpRateTicks = int64(ticks)
		case "arp_octaves":
			n, err := strconv.Atoi(a.Value)
			if err != nil || n < 1 || n > 4 {
				return cfg, fmt.Errorf("invalid arp_octaves %q", a.Value)
			}
			cfg.ArpOctaves = n
		case "arp_gate":
			n, err := strconv.Atoi(strings.TrimSuffix(a.Value, "%"))
			if err != nil || n < 10 || n > 100 {
				return cfg, fmt.Errorf("invalid arp_gate %q", a.Value)
			}
			cfg.ArpGate = n
		case "chord":
			if !notation.IsValidPatternChordMode(a.Value) {
				return cfg, fmt.Errorf("invalid chord %q", a.Value)
			}
			cfg.Chord = a.Value
		case "scale_lock":
			if !notation.IsValidPatternScaleLock(a.Value) {
				return cfg, fmt.Errorf("invalid scale_lock %q", a.Value)
			}
			cfg.ScaleLock = a.Value
		case "strum":
			if !notation.IsValidPatternStrum(a.Value) {
				return cfg, fmt.Errorf("invalid strum %q", a.Value)
			}
			cfg.Strum = a.Value
			ticks, err := parseStrumTicks(a.Value, tempoMilli)
			if err != nil {
				return cfg, err
			}
			cfg.StrumTicks = ticks
		}
	}
	return cfg, nil
}

// ParsePatternMIDIFX returns the parsed MIDI FX config for a score pattern.
func ParsePatternMIDIFX(score *notation.Score, source notation.Pattern) (MIDIFXConfig, error) {
	tempoMilli := int64(130_000)
	if score != nil && score.TempoMilli > 0 {
		tempoMilli = score.TempoMilli
	}
	return ParseMIDIFX(source.Attrs, tempoMilli)
}

// PatternHasMIDIFX reports whether a notation pattern enables any MIDI FX.
func PatternHasMIDIFX(score *notation.Score, p notation.Pattern) bool {
	cfg, err := ParsePatternMIDIFX(score, p)
	return err == nil && cfg.Active()
}

// ScoreHasMIDIFX reports whether any pattern in score uses active MIDI FX.
func ScoreHasMIDIFX(score *notation.Score) bool {
	if score == nil {
		return false
	}
	for _, p := range score.Patterns {
		if PatternHasMIDIFX(score, p) {
			return true
		}
	}
	return false
}

func parseStrumTicks(value string, tempoMilli int64) (int64, error) {
	if value == "" || value == "0" {
		return 0, nil
	}
	if strings.HasSuffix(value, "ticks") {
		n, err := strconv.ParseInt(strings.TrimSuffix(value, "ticks"), 10, 64)
		if err != nil || n < -240 || n > 240 {
			return 0, fmt.Errorf("invalid strum ticks %q", value)
		}
		return n, nil
	}
	if strings.HasSuffix(value, "ms") {
		raw := strings.TrimSuffix(value, "ms")
		milliMS, err := parseSignedMilli(raw)
		if err != nil || milliMS < -120_000 || milliMS > 120_000 {
			return 0, fmt.Errorf("invalid strum ms %q", value)
		}
		// Convert milli-milliseconds to ticks deterministically using integer rounding:
		// ticks = round(milliMS * tempoMilli * PPQ / 60_000_000_000)
		return signedRoundDiv(milliMS*tempoMilli*seq.PPQ, 60_000_000_000), nil
	}
	return 0, fmt.Errorf("invalid strum %q", value)
}

func parseSignedMilli(raw string) (int64, error) {
	if raw == "" {
		return 0, fmt.Errorf("empty number")
	}
	neg := false
	if raw[0] == '-' {
		neg = true
		raw = raw[1:]
	} else if raw[0] == '+' {
		raw = raw[1:]
	}
	if raw == "" {
		return 0, fmt.Errorf("missing digits")
	}
	wholeStr, fracStr, hasFrac := strings.Cut(raw, ".")
	whole, err := strconv.ParseInt(wholeStr, 10, 64)
	if err != nil {
		return 0, err
	}
	frac := int64(0)
	if hasFrac {
		for len(fracStr) < 3 {
			fracStr += "0"
		}
		if len(fracStr) > 3 {
			fracStr = fracStr[:3]
		}
		f, err := strconv.ParseInt(fracStr, 10, 64)
		if err != nil {
			return 0, err
		}
		frac = f
	}
	total := whole*1000 + frac
	if neg {
		total = -total
	}
	return total, nil
}

func signedRoundDiv(num, den int64) int64 {
	if num >= 0 {
		return (num + den/2) / den
	}
	return -((-num + den/2) / den)
}

var midiFXScales = map[string][]int{
	"major":          {0, 2, 4, 5, 7, 9, 11},
	"minor":          {0, 2, 3, 5, 7, 8, 10},
	"dorian":         {0, 2, 3, 5, 7, 9, 10},
	"phrygian":       {0, 1, 3, 5, 7, 8, 10},
	"lydian":         {0, 2, 4, 6, 7, 9, 11},
	"mixolydian":     {0, 2, 4, 5, 7, 9, 10},
	"harmonic_minor": {0, 2, 3, 5, 7, 8, 11},
	"pent":           {0, 3, 5, 7, 10},
	"blues":          {0, 3, 5, 6, 7, 10},
	"locrian":        {0, 1, 3, 5, 6, 8, 10},
	"melodic":        {0, 2, 3, 5, 7, 9, 11},
	"majpent":        {0, 2, 4, 7, 9},
}

var midiFXChords = map[string][]int{
	"triad":   {0, 4, 7},
	"maj7":    {0, 4, 7, 11},
	"min7":    {0, 3, 7, 10},
	"dom7":    {0, 4, 7, 10},
	"sus2":    {0, 2, 7},
	"sus4":    {0, 5, 7},
	"fifth":   {0, 7},
	"octaves": {0, 12},
	"dim":     {0, 3, 6},
	"aug":     {0, 4, 8},
}

type fxEvent struct {
	Tick         int64
	EndTick      int64
	Notes        []uint8
	Velocity     uint8
	Articulation expression.Articulation
	Expressions  []seq.PerformedExpression
	Group        uint16
}

// ApplyMIDIFX expands and transforms base into a deterministic seq.Performance
// in canonical order: scale_lock -> chord -> arp -> strum.
func ApplyMIDIFX(score *notation.Score, source notation.Pattern, base *seq.Pattern) error {
	if score == nil || base == nil || source.Kind == "drums" {
		return nil
	}
	cfg, err := ParseMIDIFX(source.Attrs, score.TempoMilli)
	if err != nil {
		return err
	}
	if !cfg.Active() {
		return nil
	}
	_ = score.MeterMap()
	authoredTranspose := int(base.Transpose)
	var events []fxEvent
	var groups []seq.ControlGroup
	var loopTicks int64
	if base.Performance != nil {
		loopTicks = base.Performance.LengthTicks
		groups = cloneKernelGroups(base.Performance.Groups)
		events = extractPerformedEvents(base.Performance, authoredTranspose)
	} else {
		loopTicks = int64(base.Len) * base.GridTicks()
		events = extractStepEvents(base, authoredTranspose, cfg.Arp != "" && cfg.Arp != "off")
	}
	if loopTicks < 30 {
		loopTicks = 30
	}
	if len(events) == 0 {
		return nil
	}

	// Canonical pipeline: scale_lock -> chord -> arp -> strum.
	if cfg.ScaleLock != "" && cfg.ScaleLock != "off" {
		scaleName := cfg.ScaleLock
		if scaleName == "on" {
			scaleName = score.Scale
		}
		applyScaleLockEvents(events, score.KeyRoot, scaleName)
	}
	if cfg.Chord != "" && cfg.Chord != "off" {
		applyChordEvents(events, cfg.Chord)
	}
	if cfg.Arp != "" && cfg.Arp != "off" {
		events = mergeSameTickEventsForArp(events)
		events = applyArpEvents(events, cfg, base.Seed, loopTicks)
	}
	notes := flattenAndStrumEvents(events, cfg.StrumTicks, loopTicks)
	notes = normalizePerformedNotes(notes, loopTicks)
	if len(notes) == 0 {
		base.Performance = nil
		return nil
	}
	perf := &seq.Performance{
		LengthTicks: loopTicks,
		Groups:      groups,
		Notes:       notes,
	}
	if err := perf.Validate(); err != nil {
		return fmt.Errorf("pattern %s midi fx: %w", source.Name, err)
	}
	*base = seq.Pattern{
		Len:         1,
		GatePercent: base.GatePercent,
		Seed:        base.Seed,
		Performance: perf,
	}
	return nil
}

func extractPerformedEvents(p *seq.Performance, transpose int) []fxEvent {
	out := make([]fxEvent, 0, len(p.Notes))
	for _, n := range p.Notes {
		pitch := clampMIDI(int(n.Note) + transpose)
		exps := append([]seq.PerformedExpression(nil), n.Expressions...)
		out = append(out, fxEvent{
			Tick:         n.Tick,
			EndTick:      n.EndTick,
			Notes:        []uint8{pitch},
			Velocity:     n.Velocity,
			Articulation: n.Articulation,
			Expressions:  exps,
			Group:        n.Group,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Tick != out[j].Tick {
			return out[i].Tick < out[j].Tick
		}
		return out[i].Notes[0] < out[j].Notes[0]
	})
	return out
}

func extractStepEvents(base *seq.Pattern, transpose int, arpActive bool) []fxEvent {
	grid := base.GridTicks()
	length := int64(base.Len)
	loopTicks := length * grid
	out := make([]fxEvent, 0, base.Len)
	for s := int64(0); s < length; s++ {
		step, err := seq.UnpackStep(base.Steps[s])
		if err != nil || !step.Gate || step.Tie {
			continue
		}
		if !seq.ProbabilityHit(step.Probability, base.Seed, 0, 0, 0, uint8(s)) {
			continue
		}
		endStep := s + 1
		for endStep < length {
			next, err := seq.UnpackStep(base.Steps[endStep])
			if err != nil || !next.Gate || !next.Tie {
				break
			}
			endStep++
		}
		start := s*grid + fxSwingDelay(base, s)
		fullEnd := endStep*grid + fxSwingDelay(base, endStep)
		if fullEnd > loopTicks {
			fullEnd = loopTicks
		}
		if start < 0 {
			start = 0
		}
		if fullEnd <= start {
			continue
		}
		var baseNotes []uint8
		if chord := base.Chords[s]; chord.Count > 0 {
			for i := uint8(0); i < chord.Count; i++ {
				baseNotes = append(baseNotes, clampMIDI(int(chord.Notes[i])+transpose))
			}
		} else {
			baseNotes = []uint8{clampMIDI(int(step.Note) + transpose)}
		}
		var exps []seq.PerformedExpression
		if base.Expression != nil && base.Expression[s].Set {
			exps = []seq.PerformedExpression{{Tick: 0, Params: base.Expression[s]}}
		}
		ratchets := step.Ratchet
		if ratchets < 1 {
			ratchets = 1
		}
		for r := uint8(0); r < ratchets; r++ {
			rStart := seq.RatchetTick(start, fullEnd, ratchets, r)
			var rSlotEnd int64
			if r+1 < ratchets {
				rSlotEnd = seq.RatchetTick(start, fullEnd, ratchets, r+1)
			} else {
				rSlotEnd = fullEnd
			}
			if rSlotEnd <= rStart {
				continue
			}
			dur := rSlotEnd - rStart
			gateDur := max(int64(1), (dur*int64(base.GatePercent)+50)/100)
			if arpActive || (endStep > s+1 && ratchets == 1 && base.GatePercent == 100) {
				gateDur = dur
			} else if endStep > s+1 && ratchets == 1 {
				// Sustain through the full tied steps and apply GatePercent only on the release step.
				held := (endStep - 1 - s) * grid
				lastGate := max(int64(1), (grid*int64(base.GatePercent)+50)/100)
				gateDur = min(dur, held+lastGate)
			}
			rEnd := min(rSlotEnd, rStart+gateDur)
			vel := seq.HumanizeVelocity(step.Velocity, base.Humanize, base.Seed, 0, 0, 0, uint8(s), r, step.Note)
			if vel < 1 {
				vel = 1
			}
			notesCopy := append([]uint8(nil), baseNotes...)
			out = append(out, fxEvent{
				Tick:        rStart,
				EndTick:     rEnd,
				Notes:       notesCopy,
				Velocity:    vel,
				Expressions: append([]seq.PerformedExpression(nil), exps...),
			})
		}
	}
	return out
}

func fxSwingDelay(p *seq.Pattern, step int64) int64 {
	if step&1 == 0 {
		return 0
	}
	return (p.GridTicks()*int64(p.SwingPermille) + 500) / 1000
}

func applyScaleLockEvents(events []fxEvent, keyRoot, scaleName string) {
	rootPC := 0
	if len(keyRoot) > 0 {
		if base, ok := chromatic[keyRoot[0]]; ok {
			rootPC = base
		}
		if len(keyRoot) > 1 {
			switch keyRoot[1] {
			case '#':
				rootPC = (rootPC + 1) % 12
			case 'b':
				rootPC = (rootPC + 11) % 12
			}
		}
	}
	intervals := midiFXScales[scaleName]
	if len(intervals) == 0 {
		switch scaleName {
		case "mixo":
			intervals = midiFXScales["mixolydian"]
		case "harmonic":
			intervals = midiFXScales["harmonic_minor"]
		default:
			intervals = midiFXScales["minor"]
		}
	}
	var allowed [12]bool
	for _, iv := range intervals {
		allowed[(rootPC+iv)%12] = true
	}
	for ei := range events {
		seen := map[uint8]bool{}
		locked := make([]uint8, 0, len(events[ei].Notes))
		for _, n := range events[ei].Notes {
			snapped := snapPitchToScale(int(n), &allowed)
			if !seen[snapped] {
				seen[snapped] = true
				locked = append(locked, snapped)
			}
		}
		sort.Slice(locked, func(i, j int) bool { return locked[i] < locked[j] })
		events[ei].Notes = locked
	}
}

func snapPitchToScale(pitch int, allowed *[12]bool) uint8 {
	if pitch < 0 {
		pitch = 0
	} else if pitch > 127 {
		pitch = 127
	}
	if allowed[pitch%12] {
		return uint8(pitch)
	}
	for d := 1; d <= 12; d++ {
		if lo := pitch - d; lo >= 0 && allowed[lo%12] {
			return uint8(lo)
		}
		if hi := pitch + d; hi <= 127 && allowed[hi%12] {
			return uint8(hi)
		}
	}
	return uint8(pitch)
}

func applyChordEvents(events []fxEvent, chordMode string) {
	intervals := midiFXChords[chordMode]
	if len(intervals) == 0 {
		return
	}
	for ei := range events {
		seen := map[uint8]bool{}
		expanded := make([]uint8, 0, len(events[ei].Notes)*len(intervals))
		for _, root := range events[ei].Notes {
			for _, iv := range intervals {
				p := int(root) + iv
				if p < 0 || p > 127 {
					continue
				}
				u := uint8(p)
				if !seen[u] {
					seen[u] = true
					expanded = append(expanded, u)
				}
			}
		}
		if len(expanded) == 0 {
			expanded = events[ei].Notes
		}
		sort.Slice(expanded, func(i, j int) bool { return expanded[i] < expanded[j] })
		events[ei].Notes = expanded
	}
}

func mergeSameTickEventsForArp(events []fxEvent) []fxEvent {
	if len(events) <= 1 {
		return events
	}
	var merged []fxEvent
	for _, ev := range events {
		if len(merged) > 0 && merged[len(merged)-1].Tick == ev.Tick {
			last := &merged[len(merged)-1]
			if ev.EndTick > last.EndTick {
				last.EndTick = ev.EndTick
			}
			if ev.Velocity > last.Velocity {
				last.Velocity = ev.Velocity
			}
			seen := map[uint8]bool{}
			for _, n := range last.Notes {
				seen[n] = true
			}
			for _, n := range ev.Notes {
				if !seen[n] {
					seen[n] = true
					last.Notes = append(last.Notes, n)
				}
			}
			sort.Slice(last.Notes, func(i, j int) bool { return last.Notes[i] < last.Notes[j] })
			continue
		}
		merged = append(merged, ev)
	}
	return merged
}

func applyArpEvents(events []fxEvent, cfg MIDIFXConfig, seed uint32, loopTicks int64) []fxEvent {
	rate := cfg.ArpRateTicks
	if rate <= 0 {
		rate = seq.TicksPerStep
	}
	gate := cfg.ArpGate
	if gate < 10 {
		gate = 80
	}
	octaves := cfg.ArpOctaves
	if octaves < 1 {
		octaves = 1
	}
	out := make([]fxEvent, 0, len(events)*2)
	for ei, ev := range events {
		pool := buildArpPool(ev.Notes, octaves)
		if len(pool) == 0 {
			continue
		}
		if cfg.Arp == "chord" {
			for slot := int64(0); ; slot++ {
				t0 := ev.Tick + slot*rate
				if t0 >= ev.EndTick || t0 >= loopTicks {
					break
				}
				slotLimit := min(ev.EndTick, min(loopTicks, t0+rate))
				gateDur := max(int64(1), (rate*int64(gate)+50)/100)
				t1 := min(slotLimit, t0+gateDur)
				if t1 <= t0 {
					continue
				}
				out = append(out, fxEvent{
					Tick:         t0,
					EndTick:      t1,
					Notes:        append([]uint8(nil), pool...),
					Velocity:     ev.Velocity,
					Articulation: ev.Articulation,
					Expressions:  scaleExpressionsForSlice(ev.Expressions, t0-ev.Tick, t1-t0),
					Group:        ev.Group,
				})
			}
			continue
		}
		order := orderedArpPool(pool, cfg.Arp)
		for slot := int64(0); ; slot++ {
			t0 := ev.Tick + slot*rate
			if t0 >= ev.EndTick || t0 >= loopTicks {
				break
			}
			slotLimit := min(ev.EndTick, min(loopTicks, t0+rate))
			gateDur := max(int64(1), (rate*int64(gate)+50)/100)
			t1 := min(slotLimit, t0+gateDur)
			if t1 <= t0 {
				continue
			}
			var pitch uint8
			if cfg.Arp == "random" {
				h := fxSplitMix64(uint64(seed)*0x9e3779b97f4a7c15 ^ uint64(ei+1)*0x517cc1b727220a95 ^ uint64(slot)*0x94d049bb133111eb ^ uint64(ev.Tick))
				pitch = pool[h%uint64(len(pool))]
			} else {
				pitch = order[int(slot%int64(len(order)))]
			}
			out = append(out, fxEvent{
				Tick:         t0,
				EndTick:      t1,
				Notes:        []uint8{pitch},
				Velocity:     ev.Velocity,
				Articulation: ev.Articulation,
				Expressions:  scaleExpressionsForSlice(ev.Expressions, t0-ev.Tick, t1-t0),
				Group:        ev.Group,
			})
		}
	}
	return out
}

func buildArpPool(notes []uint8, octaves int) []uint8 {
	seen := map[uint8]bool{}
	var pool []uint8
	for oct := 0; oct < octaves; oct++ {
		shift := oct * 12
		for _, n := range notes {
			p := int(n) + shift
			if p < 0 || p > 127 {
				continue
			}
			u := uint8(p)
			if !seen[u] {
				seen[u] = true
				pool = append(pool, u)
			}
		}
	}
	sort.Slice(pool, func(i, j int) bool { return pool[i] < pool[j] })
	return pool
}

func orderedArpPool(pool []uint8, mode string) []uint8 {
	switch mode {
	case "down":
		rev := make([]uint8, len(pool))
		for i, p := range pool {
			rev[len(pool)-1-i] = p
		}
		return rev
	case "updown":
		if len(pool) <= 2 {
			return append([]uint8(nil), pool...)
		}
		seqNotes := make([]uint8, 0, len(pool)*2-2)
		seqNotes = append(seqNotes, pool...)
		for i := len(pool) - 2; i >= 1; i-- {
			seqNotes = append(seqNotes, pool[i])
		}
		return seqNotes
	default:
		return append([]uint8(nil), pool...)
	}
}

func flattenAndStrumEvents(events []fxEvent, strumTicks, loopTicks int64) []seq.PerformedNote {
	// First collect chord groups sharing identical Tick.
	var notes []seq.PerformedNote
	if strumTicks == 0 {
		for _, ev := range events {
			for _, pitch := range ev.Notes {
				exps := clampExpressions(ev.Expressions, ev.EndTick-ev.Tick)
				notes = append(notes, seq.PerformedNote{
					Tick:         ev.Tick,
					EndTick:      min(loopTicks, ev.EndTick),
					Note:         pitch,
					Velocity:     ev.Velocity,
					Articulation: ev.Articulation,
					Expressions:  exps,
					Group:        ev.Group,
				})
			}
		}
		return notes
	}

	// Group by onset tick so simultaneous chord tones strum together regardless of source note grouping.
	type chordItem struct {
		ev    fxEvent
		pitch uint8
	}
	var flat []chordItem
	for _, ev := range events {
		for _, pitch := range ev.Notes {
			flat = append(flat, chordItem{ev: ev, pitch: pitch})
		}
	}
	sort.SliceStable(flat, func(i, j int) bool {
		if flat[i].ev.Tick != flat[j].ev.Tick {
			return flat[i].ev.Tick < flat[j].ev.Tick
		}
		return flat[i].pitch < flat[j].pitch
	})
	for i := 0; i < len(flat); {
		j := i + 1
		for j < len(flat) && flat[j].ev.Tick == flat[i].ev.Tick {
			j++
		}
		count := j - i
		for k := 0; k < count; k++ {
			item := flat[i+k]
			offset := int64(0)
			if count > 1 {
				if strumTicks > 0 {
					offset = (int64(k)*strumTicks + int64(count-1)/2) / int64(count-1)
				} else {
					span := -strumTicks
					offset = (int64(count-1-k)*span + int64(count-1)/2) / int64(count-1)
				}
			}
			t0 := item.ev.Tick + offset
			t1 := min(loopTicks, item.ev.EndTick)
			if t0 >= loopTicks {
				continue
			}
			if t1 <= t0 {
				t1 = min(loopTicks, t0+max(int64(1), item.ev.EndTick-item.ev.Tick))
			}
			if t1 <= t0 {
				continue
			}
			notes = append(notes, seq.PerformedNote{
				Tick:         t0,
				EndTick:      t1,
				Note:         item.pitch,
				Velocity:     item.ev.Velocity,
				Articulation: item.ev.Articulation,
				Expressions:  clampExpressions(item.ev.Expressions, t1-t0),
				Group:        item.ev.Group,
			})
		}
		i = j
	}
	return notes
}

func normalizePerformedNotes(notes []seq.PerformedNote, loopTicks int64) []seq.PerformedNote {
	sort.Slice(notes, func(i, j int) bool {
		if notes[i].Tick != notes[j].Tick {
			return notes[i].Tick < notes[j].Tick
		}
		if notes[i].Note != notes[j].Note {
			return notes[i].Note < notes[j].Note
		}
		return notes[i].EndTick < notes[j].EndTick
	})
	lastByPitch := map[uint8]int{}
	out := make([]seq.PerformedNote, 0, min(len(notes), seq.MaxPerformanceNotes))
	for _, n := range notes {
		if n.Tick < 0 {
			n.Tick = 0
		}
		if n.EndTick > loopTicks {
			n.EndTick = loopTicks
		}
		if n.EndTick <= n.Tick || n.Tick >= loopTicks {
			continue
		}
		if prevIdx, ok := lastByPitch[n.Note]; ok {
			prev := &out[prevIdx]
			if n.Tick == prev.Tick {
				if n.Velocity > prev.Velocity {
					prev.Velocity = n.Velocity
				}
				if n.EndTick > prev.EndTick {
					prev.EndTick = n.EndTick
					prev.Expressions = clampExpressions(prev.Expressions, prev.EndTick-prev.Tick)
				}
				continue
			}
			if prev.EndTick > n.Tick {
				prev.EndTick = n.Tick
				prev.Expressions = clampExpressions(prev.Expressions, prev.EndTick-prev.Tick)
			}
		}
		if len(out) >= seq.MaxPerformanceNotes {
			break
		}
		n.Expressions = clampExpressions(n.Expressions, n.EndTick-n.Tick)
		lastByPitch[n.Note] = len(out)
		out = append(out, n)
	}
	return out
}

func scaleExpressionsForSlice(exps []seq.PerformedExpression, offset, dur int64) []seq.PerformedExpression {
	if len(exps) == 0 || dur <= 0 {
		return nil
	}
	var out []seq.PerformedExpression
	for _, ex := range exps {
		t := ex.Tick - offset
		if t >= 0 && t <= dur {
			if len(out) > 0 && out[len(out)-1].Tick >= t {
				continue
			}
			out = append(out, seq.PerformedExpression{Tick: t, Params: ex.Params})
		}
	}
	if len(out) == 0 && len(exps) > 0 {
		last := exps[0].Params
		for _, ex := range exps {
			if ex.Tick <= offset {
				last = ex.Params
			}
		}
		if last.Set {
			out = []seq.PerformedExpression{{Tick: 0, Params: last}}
		}
	}
	return out
}

func clampExpressions(exps []seq.PerformedExpression, dur int64) []seq.PerformedExpression {
	if len(exps) == 0 || dur <= 0 {
		return nil
	}
	var out []seq.PerformedExpression
	prev := int64(-1)
	for _, ex := range exps {
		if ex.Tick < 0 || ex.Tick > dur || ex.Tick <= prev || !ex.Params.Set {
			continue
		}
		out = append(out, ex)
		prev = ex.Tick
	}
	return out
}

func clampMIDI(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 127 {
		return 127
	}
	return uint8(v)
}

func fxSplitMix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func cloneKernelGroups(groups []seq.ControlGroup) []seq.ControlGroup {
	if len(groups) == 0 {
		return nil
	}
	out := make([]seq.ControlGroup, len(groups))
	for i, g := range groups {
		out[i] = seq.ControlGroup{
			Name:   g.Name,
			Points: append([]seq.GroupPoint(nil), g.Points...),
		}
	}
	return out
}

func cloneKernelPerformance(p *seq.Performance) *seq.Performance {
	if p == nil {
		return nil
	}
	out := &seq.Performance{
		LengthTicks: p.LengthTicks,
		Groups:      cloneKernelGroups(p.Groups),
		Notes:       make([]seq.PerformedNote, len(p.Notes)),
	}
	for i, n := range p.Notes {
		out.Notes[i] = n
		out.Notes[i].Expressions = append([]seq.PerformedExpression(nil), n.Expressions...)
	}
	return out
}
