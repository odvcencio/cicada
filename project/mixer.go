package project

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/notation"
)

// CompileMixerParams resolves a track's local mixer values. Name resolution
// for effect sends and inserts happens after all declarations are collected.
func CompileMixerParams(track notation.Track) (Mixer, error) {
	mixer := defaultMixer()
	var legacyPre bool
	for _, param := range track.Params {
		switch param.Name {
		case "level":
			if param.Value == "off" {
				mixer.Mute, mixer.muteSet = true, true
				continue
			}
			value, unit, err := parseBaseValue(param.Value)
			if err != nil || unit != "db" {
				return mixer, fmt.Errorf("level requires dB or off")
			}
			mixer.GainDB = value
			mixer.Level = &Value{Unit: "db", Number: &value}
		case "pan":
			value, unit, err := parseBaseValue(param.Value)
			if err != nil || unit != "unit" {
				return mixer, fmt.Errorf("pan requires a unitless value")
			}
			mixer.Pan = value
			mixer.panSet = true
		case "insert":
			if param.Value == "none" {
				mixer.Insert, mixer.Inserts = "none", []string{}
				continue
			}
			parts := strings.Fields(param.Value)
			var names []string
			for _, part := range parts {
				if part != "->" {
					names = append(names, part)
				}
			}
			if track.Name != "master" && len(names) > 8 {
				return mixer, fmt.Errorf("track insert chain exceeds eight stages")
			}
			if len(names) == 0 {
				return mixer, fmt.Errorf("insert requires an effect name or none")
			}
			mixer.Insert, mixer.Inserts = names[0], names
		case "send_a", "send_b":
			value, err := strconv.ParseFloat(param.Value, 64)
			if err != nil {
				return mixer, fmt.Errorf("%s requires a unitless value", param.Name)
			}
			if param.Name == "send_a" {
				mixer.SendA = value
			} else {
				mixer.SendB = value
			}
		case "send_pre":
			on, ok := sourceSwitch(param.Value)
			if !ok {
				return mixer, fmt.Errorf("send_pre requires a switch")
			}
			legacyPre = on
		case "send":
			value, err := projectValue(param.Value)
			if err != nil {
				return mixer, err
			}
			if value.Number == nil {
				return mixer, fmt.Errorf("send level must be numeric")
			}
			if value.Unit == "unit" {
				value.Unit = "ratio"
			}
			if value.Unit == "ratio" && (*value.Number < 0 || *value.Number > 1) {
				return mixer, fmt.Errorf("send level must be a linear gain from 0 to 1")
			}
			if value.Unit == "db" && (*value.Number < -60 || *value.Number > 0) {
				return mixer, fmt.Errorf("send level must be between -60 and 0 dB")
			}
			if value.Unit != "ratio" && value.Unit != "db" {
				return mixer, fmt.Errorf("send level requires linear gain or dB")
			}
			tap := "post"
			if param.Pre {
				tap = "pre"
			}
			mixer.Sends = append(mixer.Sends, MixerSend{To: param.Target, Level: value, Tap: tap})
		case "out", "bus":
			mixer.Bus = param.Value
			mixer.Out = stringPointer(param.Value)
		case "trim":
			value, unit, err := parseBaseValue(param.Value)
			if err != nil || unit != "db" || math.IsNaN(value) || math.IsInf(value, 0) || value < -24 || value > 24 {
				return mixer, fmt.Errorf("trim must be -24 to +24 dB")
			}
			mixer.Trim = &Value{Unit: "db", Number: &value}
		case "polarity":
			if param.Value != "normal" && param.Value != "invert" {
				return mixer, fmt.Errorf("polarity must be normal or invert")
			}
			mixer.Polarity = param.Value
		case "stereo":
			if param.Value != "balance" && param.Value != "mono" && param.Value != "dual" {
				return mixer, fmt.Errorf("stereo must be balance, mono or dual")
			}
			mixer.Stereo = param.Value
		case "pan_left", "pan_right":
			value, unit, err := parseBaseValue(param.Value)
			if err != nil || unit != "unit" || math.IsNaN(value) || math.IsInf(value, 0) || value < -1 || value > 1 {
				return mixer, fmt.Errorf("%s must be -1 to 1", param.Name)
			}
			if param.Name == "pan_left" {
				mixer.PanLeft = &value
			} else {
				mixer.PanRight = &value
			}
		case "mute", "solo":
			on, ok := sourceSwitch(param.Value)
			if !ok {
				return mixer, fmt.Errorf("%s requires on or off", param.Name)
			}
			if param.Name == "mute" {
				mixer.Mute, mixer.muteSet = on, true
			} else {
				mixer.Solo, mixer.soloSet = on, true
			}
		}
	}
	if legacyPre {
		mixer.SendPre = true
		for i := range mixer.Sends {
			if mixer.Sends[i].Level.Number != nil && *mixer.Sends[i].Level.Number > 0 {
				mixer.Sends[i].Tap = "pre"
			}
		}
	}
	return mixer, validateMixer(mixer)
}

func validateMixer(mixer Mixer) error {
	if math.IsNaN(mixer.GainDB) || math.IsInf(mixer.GainDB, 0) || mixer.GainDB < -60 || mixer.GainDB > 6 || math.IsNaN(mixer.Pan) || math.IsInf(mixer.Pan, 0) || mixer.Pan < -1 || mixer.Pan > 1 {
		return fmt.Errorf("dry mixer level must be -60..+6 dB and pan -1..1")
	}
	if math.IsNaN(mixer.SendA) || math.IsInf(mixer.SendA, 0) || mixer.SendA < 0 || mixer.SendA > 1 {
		return fmt.Errorf("send_a must be 0 to 1")
	}
	if math.IsNaN(mixer.SendB) || math.IsInf(mixer.SendB, 0) || mixer.SendB < 0 || mixer.SendB > 1 {
		return fmt.Errorf("send_b must be 0 to 1")
	}
	if !validID(mixer.Bus) {
		return fmt.Errorf("bus must be a valid bus ID")
	}
	if mixer.Trim != nil && (mixer.Trim.Number == nil || mixer.Trim.Unit != "db" || !finite(*mixer.Trim.Number) || *mixer.Trim.Number < -24 || *mixer.Trim.Number > 24) {
		return fmt.Errorf("trim must be -24 to +24 dB")
	}
	if mixer.Polarity != "" && mixer.Polarity != "normal" && mixer.Polarity != "invert" {
		return fmt.Errorf("polarity must be normal or invert")
	}
	if mixer.Stereo != "" && mixer.Stereo != "balance" && mixer.Stereo != "mono" && mixer.Stereo != "dual" {
		return fmt.Errorf("stereo must be balance, mono or dual")
	}
	for _, pan := range []*float64{mixer.PanLeft, mixer.PanRight} {
		if pan != nil && (!finite(*pan) || *pan < -1 || *pan > 1) {
			return fmt.Errorf("pan_left and pan_right must be -1 to 1")
		}
	}
	if (mixer.PanLeft != nil || mixer.PanRight != nil) && mixer.Stereo != "dual" {
		return fmt.Errorf("pan_left and pan_right need stereo = dual")
	}
	if mixer.Stereo == "dual" && mixer.Pan != 0 {
		return fmt.Errorf("pan must be 0 or absent with stereo = dual; place the channels with pan_left and pan_right")
	}
	return nil
}

// StripSettings returns the engine form of a track's channel strip: trim in
// dB, whether polarity is inverted, the stereo mode (0 balance, 1 mono, 2
// dual) and the two dual pans. Absent settings give the defaults, which leave
// the signal untouched.
func (m Mixer) StripSettings() (trimDB float64, invert bool, stereo uint8, panLeft, panRight float64) {
	if m.Trim != nil && m.Trim.Number != nil {
		trimDB = *m.Trim.Number
	}
	invert = m.Polarity == "invert"
	switch m.Stereo {
	case "mono":
		stereo = 1
	case "dual":
		stereo = 2
	}
	panLeft, panRight = -1, 1
	if m.PanLeft != nil {
		panLeft = *m.PanLeft
	}
	if m.PanRight != nil {
		panRight = *m.PanRight
	}
	return
}

// firstStripSetting names a channel strip setting that is written, or "". A
// bus or the master has none, as the source form says.
func (m Mixer) firstStripSetting() string {
	switch {
	case m.Trim != nil:
		return "trim"
	case m.Polarity != "":
		return "polarity"
	case m.Stereo != "":
		return "stereo"
	case m.PanLeft != nil:
		return "pan_left"
	case m.PanRight != nil:
		return "pan_right"
	}
	return ""
}

// HasStrip reports whether any channel strip setting is written.
func (m Mixer) HasStrip() bool {
	return m.Trim != nil || m.Polarity != "" || m.Stereo != "" || m.PanLeft != nil || m.PanRight != nil
}

func sourceSwitch(source string) (bool, bool) {
	switch source {
	case "on", "true":
		return true, true
	case "off", "false":
		return false, true
	default:
		return false, false
	}
}

func stringPointer(value string) *string { return &value }

func isMixerSourceParam(name string) bool {
	switch name {
	case "level", "pan", "insert", "send_a", "send_b", "send_pre", "bus", "mute", "solo", "send", "out",
		"trim", "polarity", "stereo", "pan_left", "pan_right":
		return true
	default:
		return false
	}
}

// IsStripSetting reports whether name is one of the channel strip settings.
func IsStripSetting(name string) bool {
	switch name {
	case "trim", "polarity", "stereo", "pan_left", "pan_right":
		return true
	}
	return false
}

// TrackMixerSource returns the track as the mixer reads it: without a channel
// strip name that the track's instrument declares, which is the instrument's
// parameter (as glide is) and not a mixer setting.
func TrackMixerSource(score *notation.Score, track notation.Track) notation.Track {
	if score == nil {
		return track
	}
	var kept []notation.Param
	for i, param := range track.Params {
		if IsStripSetting(param.Name) && notation.TrackDeclaresParam(score, track, param.Name) {
			if kept == nil {
				kept = append(make([]notation.Param, 0, len(track.Params)), track.Params[:i]...)
			}
			continue
		}
		if kept != nil {
			kept = append(kept, param)
		}
	}
	if kept != nil {
		track.Params = kept
	}
	return track
}

// IsMixerSourceParam reports whether a notation parameter belongs to the mixer.
func IsMixerSourceParam(name string) bool { return isMixerSourceParam(name) }

// slotKinds is effectKinds with every reverb after the first marked
// "reverb-extra": only a send to the first reverb, return slot B, is the
// legacy send B. Later reverbs take slots C to H.
func slotKinds(score *notation.Score, effectKinds map[string]string) map[string]string {
	kinds := effectKinds
	first, copied := true, false
	for _, effect := range score.Effects {
		if effectKinds[effect.Name] != "reverb" || masterInserts(score, effect.Name) || insertedOnTrackOrBus(score, effect.Name) {
			continue
		}
		if first {
			first = false
			continue
		}
		if !copied {
			kinds, copied = make(map[string]string, len(effectKinds)), true
			for name, kind := range effectKinds {
				kinds[name] = kind
			}
		}
		kinds[effect.Name] = "reverb-extra"
	}
	return kinds
}

func insertedOnTrackOrBus(score *notation.Score, name string) bool {
	for _, track := range score.Tracks {
		for _, param := range track.Params {
			if param.Name == "insert" {
				for _, field := range strings.Fields(param.Value) {
					if field == name {
						return true
					}
				}
			}
		}
	}
	for _, bus := range score.Buses {
		if bus.Name == "music" || bus.Name == "sfx" {
			continue
		}
		for _, param := range bus.Params {
			if param.Name == "insert" {
				for _, field := range strings.Fields(param.Value) {
					if field == name {
						return true
					}
				}
			}
		}
	}
	return false
}

// masterInserts reports whether the score's master chain inserts name.
func masterInserts(score *notation.Score, name string) bool {
	for _, param := range score.Master {
		if param.Name == "insert" {
			for _, field := range strings.Fields(param.Value) {
				if field == name {
					return true
				}
			}
		}
	}
	return false
}

func resolveNamedMixer(mixer *Mixer, source notation.Track, effectKinds map[string]string) {
	if mixer == nil {
		return
	}
	if mixer.Inserts == nil && mixer.Insert != "none" {
		mixer.Inserts = []string{mixer.Insert}
	}
	mixer.Sends = nil
	legacyPre := mixer.SendPre
	for _, param := range source.Params {
		target, value, tap := "", Value{}, "post"
		switch param.Name {
		case "send":
			target = param.Target
			value, _ = projectValue(param.Value)
			if value.Unit == "unit" {
				value.Unit = "ratio"
			}
			if param.Pre || legacyPre {
				tap = "pre"
			}
		case "send_a", "send_b":
			linear, err := strconv.ParseFloat(param.Value, 64)
			if err != nil || linear == 0 {
				continue
			}
			kind := "delay"
			if param.Name == "send_b" {
				kind = "reverb"
			}
			for name, effectKind := range effectKinds {
				if effectKind == kind || kind == "delay" && effectKind == "tape" || effectKind == "" && name == kind {
					target = name
					break
				}
			}
			value = Value{Unit: "ratio", Number: &linear}
			if mixer.SendPre {
				tap = "pre"
			}
		default:
			continue
		}
		if value.Number == nil {
			continue
		}
		mixer.Sends = append(mixer.Sends, MixerSend{To: target, Level: value, Tap: tap})
		kind := effectKinds[target]
		if kind == "" {
			kind = target
		}
		linear := *value.Number
		if value.Unit == "db" {
			linear = detmath.Pow(10, linear/20)
		}
		switch kind {
		case "delay", "tape":
			mixer.SendA = linear
		case "reverb":
			mixer.SendB = linear
		}
	}
}

// exportTailRangeError refuses an export tail outside the renderer's range.
// The score's export block and the JSON form share it, so check and the JSON
// form give one message, which names the export and the value, under one code:
// CICADA-PARAM, the catalogue's code for a setting out of range.
func exportTailRangeError(id string, tail Value) error {
	if tail.Number == nil || tail.Unit != "ms" {
		return fmt.Errorf("export %s tail must be a time from 0 to %ds", id, MaxRenderTailSeconds)
	}
	return fmt.Errorf("export %s tail %ss is outside 0 to %ds", id, strconv.FormatFloat(*tail.Number/1000, 'f', -1, 64), MaxRenderTailSeconds)
}

func compileExport(source notation.Export) (Export, error) {
	out := Export{ID: source.Name}
	for _, param := range source.Params {
		value, err := projectValue(param.Value)
		if err != nil {
			return Export{}, fmt.Errorf("export %s %s: %w", source.Name, param.Name, err)
		}
		switch param.Name {
		case "rate":
			if value.Number == nil || value.Unit != "hz" || math.Trunc(*value.Number) != *value.Number || *value.Number < 8000 || *value.Number > 192000 {
				return Export{}, fmt.Errorf("export rate must be an integer from 8000Hz to 192000Hz")
			}
			rate := int(*value.Number)
			out.Rate = &rate
		case "bits":
			number, err := strconv.Atoi(param.Value)
			if err != nil || number != 16 && number != 24 && number != 32 {
				return Export{}, fmt.Errorf("export bits must be 16, 24, or 32")
			}
			out.Bits = &number
		case "tail":
			if value.Number == nil || value.Unit != "ms" || *value.Number < 0 || *value.Number > MaxRenderTailSeconds*1000 {
				return Export{}, exportTailRangeError(source.Name, value)
			}
			out.Tail = &value
		case "loudness":
			if value.Number == nil || value.Unit != "lufs" && value.Unit != "lu" || *value.Number < -70 || *value.Number > 0 {
				return Export{}, fmt.Errorf("export loudness must be -70 to 0 LUFS")
			}
			out.Loudness = &value
		case "true_peak":
			if value.Number == nil || value.Unit != "dbtp" || *value.Number < -20 || *value.Number > 0 {
				return Export{}, fmt.Errorf("export true_peak must be -20 to 0 dBTP")
			}
			out.TruePeak = &value
		case "normalize":
			on, ok := sourceSwitch(param.Value)
			if !ok {
				return Export{}, fmt.Errorf("export normalize must be on or off")
			}
			out.Normalize = &on
		default:
			return Export{}, fmt.Errorf("unknown export setting %s", param.Name)
		}
	}
	return out, nil
}

func sourceUsesNamedMixer(score *notation.Score) bool {
	if score == nil || len(score.Buses) > 0 || score.HasMaster || len(score.Exports) > 0 {
		return score != nil && (len(score.Buses) > 0 || score.HasMaster || len(score.Exports) > 0)
	}
	for _, effect := range score.Effects {
		if !effect.Legacy {
			return true
		}
	}
	for _, track := range score.Tracks {
		for _, param := range track.Params {
			if IsStripSetting(param.Name) && notation.TrackDeclaresParam(score, track, param.Name) {
				continue // the instrument's own parameter, which does not make the score /2
			}
			switch param.Name {
			case "send", "out", "mute", "solo", "trim", "polarity", "stereo", "pan_left", "pan_right":
				return true
			case "level":
				if param.Value == "off" {
					return true
				}
			case "insert":
				if strings.Contains(param.Value, "->") {
					return true
				}
			}
		}
	}
	return false
}

func routedEffects(score *notation.Score) []notation.Effect {
	// Edition 1 routes returns by effect kind and preserves implicit instances.
	if score.Version == 1 {
		return append([]notation.Effect(nil), score.Effects...)
	}
	routed := map[string]bool{}
	visit := func(params []notation.Param) {
		for _, param := range params {
			switch param.Name {
			case "insert":
				for _, name := range strings.Fields(param.Value) {
					routed[name] = true
				}
			case "send":
				routed[param.Target] = true
			}
		}
	}
	for _, track := range score.Tracks {
		visit(track.Params)
	}
	for _, bus := range score.Buses {
		visit(bus.Params)
	}
	visit(score.Master)
	effects := make([]notation.Effect, 0, len(score.Effects))
	for _, effect := range score.Effects {
		if score.Origins[effect.Name].Library == "" || routed[effect.Name] {
			effects = append(effects, effect)
		}
	}
	return effects
}

// ReverbReturns names the reverbs that get a return slot, in slot order (B,
// then C to H), exactly as FromScore selects them: presets resolved, library
// effects kept only when a track or bus sends to them or inserts them, and
// master-chain effects left out. A library reverb that only a scene addresses
// gets no slot, so it is not counted.
func ReverbReturns(score *notation.Score) []string {
	if score == nil {
		return nil
	}
	resolved, _ := notation.ResolvePresets(score)
	if resolved == nil {
		resolved = score
	}
	var names []string
	for _, effect := range routedEffects(resolved) {
		kind := effect.Kind
		if kind == "" {
			kind = effect.Name
		}
		if kind == "reverb" && !masterInserts(resolved, effect.Name) && !insertedOnTrackOrBus(resolved, effect.Name) {
			names = append(names, effect.Name)
		}
	}
	return names
}

// ValidateGroupBusDAG verifies that user group bus routing is acyclic and
// returns the topological index order (feeders before the buses they feed)
// into the user group bus slice (excluding "music" and "sfx"). A bus feeds
// another through its out and through each send to it.
func ValidateGroupBusDAG(buses []Bus) ([]int, error) {
	userIdx := make(map[string]int, len(buses))
	var userBuses []Bus
	for _, bus := range buses {
		if bus.ID == "music" || bus.ID == "sfx" {
			continue
		}
		userIdx[bus.ID] = len(userBuses)
		userBuses = append(userBuses, bus)
	}
	type edge struct {
		to   int
		kind string
	}
	edges := make([][]edge, len(userBuses))
	for i, b := range userBuses {
		if b.Mixer.Out != nil {
			if dep, ok := userIdx[*b.Mixer.Out]; ok {
				edges[i] = append(edges[i], edge{dep, "output"})
			}
		}
		for _, send := range b.Mixer.Sends {
			if dep, ok := userIdx[send.To]; ok {
				edges[i] = append(edges[i], edge{dep, "send"})
			}
		}
	}
	state := make([]uint8, len(userBuses))
	var visit func(int) error
	visit = func(i int) error {
		state[i] = 1
		for _, e := range edges[i] {
			if state[e.to] == 1 {
				return fmt.Errorf("CICADA-ROUTE: bus %s %s routing forms a cycle involving %s", userBuses[i].ID, e.kind, userBuses[e.to].ID)
			}
			if state[e.to] == 0 {
				if err := visit(e.to); err != nil {
					return err
				}
			}
		}
		state[i] = 2
		return nil
	}
	for i := range userBuses {
		if state[i] == 0 {
			if err := visit(i); err != nil {
				return nil, err
			}
		}
	}
	inDegree := make([]int, len(userBuses))
	for i := range userBuses {
		for _, e := range edges[i] {
			inDegree[e.to]++
		}
	}
	queued := make([]bool, len(userBuses))
	order := make([]int, 0, len(userBuses))
	for len(order) < len(userBuses) {
		picked := -1
		for i := range userBuses {
			if !queued[i] && inDegree[i] == 0 {
				picked = i
				break
			}
		}
		if picked < 0 {
			return nil, fmt.Errorf("CICADA-ROUTE: bus output routing forms a cycle")
		}
		queued[picked] = true
		order = append(order, picked)
		for _, e := range edges[picked] {
			inDegree[e.to]--
		}
	}
	return order, nil
}

// GroupBusRootOut returns the root destination ("master" or "music") of the
// named user group bus, following any intermediate user group buses.
func GroupBusRootOut(buses []Bus, id string) string {
	byID := make(map[string]Bus, len(buses))
	for _, bus := range buses {
		if bus.ID != "music" && bus.ID != "sfx" {
			byID[bus.ID] = bus
		}
	}
	cur := id
	for steps := 0; steps <= len(byID); steps++ {
		b, ok := byID[cur]
		if !ok || b.Mixer.Out == nil {
			return "music"
		}
		out := *b.Mixer.Out
		if out == "master" || out == "music" {
			return out
		}
		cur = out
	}
	return "music"
}

// busLevelOff reports whether a bus is off through `level = off`, which a
// level automation lane can lift, and not through `mute`, which none can.
func busLevelOff(bus Bus) bool {
	return bus.Mixer.Mute && bus.Mixer.Level != nil && bus.Mixer.Level.Text == "off"
}

// sendGainLinear returns a send's level as a linear gain.
func sendGainLinear(send MixerSend) float64 {
	gain := *send.Level.Number
	if send.Level.Unit == "db" {
		gain = paramdefs.SendGainFromDB(gain)
	}
	return gain
}

// isGroupBusID reports whether id names a user group bus.
func isGroupBusID(p *Project, id string) bool {
	if id == "music" || id == "sfx" {
		return false
	}
	for _, bus := range p.Buses {
		if bus.ID == id {
			return true
		}
	}
	return false
}

// validateGroupBusSend checks one send to a user group bus. owner reads
// "track kick" or "bus drums"; out is the owner's output target; seen holds
// the buses it already sends to.
func validateGroupBusSend(owner, ownerID, out string, send MixerSend, seen map[string]bool) error {
	if send.To == ownerID && strings.HasPrefix(owner, "bus ") {
		return fmt.Errorf("CICADA-ROUTE: %s cannot send to itself", owner)
	}
	if out != "" && send.To == out {
		return fmt.Errorf("CICADA-ROUTE: %s sends to bus %s, which is also its out; it would feed the bus twice", owner, send.To)
	}
	if seen[send.To] {
		return fmt.Errorf("CICADA-DUPLICATE: %s has multiple sends to %s", owner, send.To)
	}
	seen[send.To] = true
	if send.Tap != "" && send.Tap != "pre" && send.Tap != "post" {
		return fmt.Errorf("%s send tap %q is invalid", owner, send.Tap)
	}
	if send.Level.Number == nil || send.Level.Text != "" || !finite(*send.Level.Number) {
		return fmt.Errorf("%s send to %s needs a numeric level", owner, send.To)
	}
	unit, value := send.Level.Unit, *send.Level.Number
	if unit == "ratio" || unit == "unit" {
		if value < 0 || value > 1 {
			return fmt.Errorf("%s linear send is outside 0..1", owner)
		}
	} else if unit != "db" || value < -60 || value > 0 {
		return fmt.Errorf("CICADA-UNSUPPORTED: %s send level is outside the engine range", owner)
	}
	return nil
}

// busOutID returns the user bus a bus's out names, or "".
func busOutID(bus Bus) string {
	if bus.Mixer.Out == nil {
		return ""
	}
	return *bus.Mixer.Out
}
