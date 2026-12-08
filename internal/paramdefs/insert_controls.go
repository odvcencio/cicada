package paramdefs

import (
	"fmt"
	"strings"
)

// Insert control slots.
//
// A track's insert chain holds up to InsertSlotStages effects. The registry
// rows insert.track.s<stage>.c<control> (one per stage and control, 48 in all)
// are the kernel addresses of their live settings. A row has no meaning of its
// own: the kind of the effect at the stage decides what control c0 to c5 is,
// through the table below. The stage is the effect's position in the track's
// insert chain, counted from 0.
//
// The rows carry no voices, so no score path can name them (a path typed as
// <track>.insert_s2_c0 is unknown, as for the instrument.p slots). A score
// writes <effect>.<setting>, and the resolver picks the row.
//
// Adding a kind: append one InsertKind below, and add the matching case in
// kernel/engine/insert_slots.go. TestInsertSlotTableMatchesEngine fails until
// both agree.

// Slot counts. The registry rows are part of the published parameter ABI.
const (
	InsertSlotStages   = 8
	InsertSlotControls = 6
)

// IsInsertSlot reports whether a registry row is a track insert slot.
func IsInsertSlot(d Descriptor) bool {
	return strings.HasPrefix(d.ID, "insert.track.") || strings.HasPrefix(d.ID, "insert.bus.")
}

// IsInsertBusSlot reports whether a registry row is a group bus insert slot.
// The 48 rows insert.bus.s<stage>.c<control> follow the track rows, in the same
// stage and control order, with the bus scope: a command's track byte is the
// bus's index, as for mix.bus.level.
func IsInsertBusSlot(d Descriptor) bool { return strings.HasPrefix(d.ID, "insert.bus.") }

// InsertBusSlotID is the registry ID of the bus row for a stage and a control.
func InsertBusSlotID(stage, control int) string {
	return fmt.Sprintf("insert.bus.s%d.c%d", stage, control)
}

// InsertSlotID is the registry ID of the row for a stage and a control.
func InsertSlotID(stage, control int) string {
	return fmt.Sprintf("insert.track.s%d.c%d", stage, control)
}

// InsertControl is one live setting of an insert kind, in the units and range
// the processor's own Validate accepts.
type InsertControl struct {
	Name    string
	Unit    string // the registry unit word: dB, Hz, ms, ratio or ""
	Min     float64
	Max     float64
	Default float64
	Step    float64
	Curve   string
	Meaning string
}

// InsertKind lists the live settings of one kind of insert effect, in slot
// order: Controls[0] is c0.
type InsertKind struct {
	Kind     string // the effect kind a score declares: fx <name> <kind>
	Noun     string // "a compressor", for refusal text
	Of       string // appended to the list of live settings, such as "of band 1"
	Controls []InsertControl
}

var insertKinds = []InsertKind{
	{Kind: "eq", Noun: "an EQ", Of: "of band 1", Controls: []InsertControl{
		{"frequency", "Hz", 10, 19845, 1000, 1, "log", "centre or corner frequency of the EQ's band 1"},
		{"q", "ratio", 0.1, 20, 1, 0.01, "linear", "width of the EQ's band 1; a peak band at -24 dB with a high q is a notch"},
		{"gain", "dB", -24, 24, 0, 0.1, "linear", "boost or cut of the EQ's band 1"},
	}},
	{Kind: "drive", Noun: "a drive", Controls: []InsertControl{
		{"gain", "dB", 0, 36, 0, 0.1, "linear", "how hard the drive pushes the signal into its curve"},
		{"tone", "Hz", 1000, 20000, 12000, 1, "log", "low-pass corner of the drive's tone filter"},
		{"mix", "ratio", 0, 1, 1, 0.01, "linear", "balance between the driven (1) and dry (0) signal"},
	}},
	{Kind: "comp", Noun: "a compressor", Controls: []InsertControl{
		{"threshold", "dB", -60, 0, -18, 0.1, "linear", "level above which the compressor reduces gain"},
		{"ratio", "ratio", 1, 100, 4, 0.01, "linear", "how strongly level above the threshold is reduced"},
		{"attack", "ms", 0.01, 100, 10, 0.01, "log", "how quickly gain reduction starts when the level rises"},
		{"release", "ms", 10, 1000, 100, 0.1, "log", "how quickly gain reduction recovers when the level falls"},
		{"makeup", "dB", -24, 24, 0, 0.1, "linear", "gain added after compression; writing it replaces automatic makeup"},
		{"mix", "ratio", 0, 1, 1, 0.01, "linear", "balance between compressed (1) and dry (0) signal, for parallel compression"},
	}},
	{Kind: "ampcab", Noun: "an amp and cabinet", Controls: []InsertControl{
		{"drive", "", 0, 1, 0.35, 0.01, "linear", "preamp drive; higher values add distortion"},
		{"tone", "", 0, 1, 0.5, 0.01, "linear", "tone stack, from dark (0) to bright (1)"},
		{"output", "dB", -24, 12, 0, 0.1, "linear", "output level after the cabinet"},
	}},
	{Kind: "chorus", Noun: "a chorus", Controls: []InsertControl{
		{"rate", "Hz", 0.05, 5, 0.6, 0.01, "linear", "speed of the chorus's pitch motion"},
		{"depth", "ms", 0, 8, 3, 0.1, "linear", "size of the chorus's delay swing"},
		{"spread", "", 0, 1, 1, 0.01, "linear", "how far apart the left and right voices sit"},
		{"mix", "", 0, 1, 0.5, 0.01, "linear", "balance between the chorused (1) and dry (0) signal"},
	}},
	{Kind: "delay", Noun: "a delay", Controls: []InsertControl{
		{"feedback", "", 0, 0.95, 0.35, 0.01, "linear", "how much of each repeat feeds the next"},
		{"mix", "", 0, 1, 1, 0.01, "linear", "balance between the echo (1) and dry (0) signal"},
		{"damp", "Hz", 1000, 16000, 6000, 1, "log", "low-pass corner that darkens each repeat"},
		{"width", "", 0, 1, 1, 0.01, "linear", "stereo width of the echo"},
	}},
	{Kind: "reverb", Noun: "a reverb", Controls: []InsertControl{
		{"mix", "", 0, 1, 1, 0.01, "linear", "balance between the reverb (1) and dry (0) signal"},
		{"decay", "ms", 300, 12000, 2400, 1, "log", "how long the reverb tail takes to fall by 60 dB"},
		{"damp", "Hz", 2000, 16000, 8000, 1, "log", "low-pass corner that darkens the tail"},
		{"size", "", 0.5, 1.5, 1, 0.01, "linear", "size of the room"},
		{"predelay", "ms", 0, 200, 0, 1, "linear", "gap before the reverb starts"},
		{"highpass", "Hz", 40, 400, 120, 1, "log", "high-pass corner that keeps low rumble out of the tail"},
	}},
}

// InsertKinds returns the live insert kinds in table order.
func InsertKinds() []InsertKind { return append([]InsertKind(nil), insertKinds...) }

// InsertKindControls returns the live settings of a kind in slot order, or nil
// for a kind that has none.
func InsertKindControls(kind string) []InsertControl {
	for _, k := range insertKinds {
		if k.Kind == kind {
			return k.Controls
		}
	}
	return nil
}

// InsertControlIndex returns the slot (0 to 5) of a setting of a kind.
func InsertControlIndex(kind, setting string) (int, bool) {
	for i, c := range InsertKindControls(kind) {
		if c.Name == setting {
			return i, true
		}
	}
	return 0, false
}

// InsertSlotDescriptor describes setting number control of the effect at stage
// as a live track control. Its ID is the registry row; its range and unit come
// from the kind table.
func InsertSlotDescriptor(kind string, stage, control int) (Descriptor, bool) {
	controls := InsertKindControls(kind)
	if stage < 0 || stage >= InsertSlotStages || control < 0 || control >= len(controls) {
		return Descriptor{}, false
	}
	c := controls[control]
	return Descriptor{
		Type: "number", ID: InsertSlotID(stage, control), Path: c.Name, Source: c.Name, Scope: "track",
		Unit: c.Unit, Min: c.Min, Max: c.Max, Default: c.Default, Curve: c.Curve, DisplayStep: c.Step,
		SmoothingMS: 5, Live: true, Automatable: true, Persist: "source",
	}, true
}

// InsertBusSlotDescriptor is InsertSlotDescriptor for a group bus: the same
// setting, unit and range, on the row of the bus scope.
func InsertBusSlotDescriptor(kind string, stage, control int) (Descriptor, bool) {
	d, ok := InsertSlotDescriptor(kind, stage, control)
	if ok {
		d.ID, d.Scope = InsertBusSlotID(stage, control), "bus"
	}
	return d, ok
}

// insertLiveSettings reads "frequency, q and gain".
func insertLiveSettings(kind string) string {
	var names []string
	for _, c := range InsertKindControls(kind) {
		names = append(names, c.Name)
	}
	return joinWords(names)
}

func joinWords(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// InsertLiveKinds reads "eq, drive, comp, ampcab, chorus, delay and reverb".
func InsertLiveKinds() string {
	var names []string
	for _, k := range insertKinds {
		names = append(names, k.Kind)
	}
	return joinWords(names)
}

// kindNouns names the kinds that have no live controls, for refusal text.
var kindNouns = map[string]string{
	"deesser": "a de-esser", "transient": "a transient shaper", "width": "a stereo width effect",
	"multiband": "a multiband compressor", "phaser": "a phaser", "gate": "a gate", "bitcrush": "a bitcrusher",
	"convolution": "a convolution reverb", "tape": "a tape echo", "limiter": "a limiter", "clipper": "a clipper",
}

// fixedKindReasons say why a kind that is not in the table has no live control.
var fixedKindReasons = map[string]string{
	"deesser":     "its detector and filters are built once and it has no setter",
	"transient":   "it has no setter, and a nonzero attack or sustain gives it 1 ms of latency, so a live change could move the track's timing",
	"width":       "it has no setter",
	"multiband":   "its crossover filters are built once and it has no setter",
	"phaser":      "its stage count (4, 6 or 8) is fixed and it has no setter",
	"gate":        "its lookahead sets the track's latency and it has no setter",
	"bitcrush":    "its bit depth and hold rate have no setter",
	"convolution": "its preset and partition size set the impulse response and the latency, and it has no setter",
	"tape":        "its processor takes live changes as the delay's does, but this table does not list it yet",
}

// fixedSettingReasons say why one setting of a live kind is not a slot.
var fixedSettingReasons = map[string]string{
	"eq.type":        "a filter type change swaps the filter's shape under its running state, which clicks",
	"eq.sidechain":   "the key source is fixed when the score is built",
	"drive.shape":    "the shape is a name, and a slot carries a number",
	"comp.knee":      "the six slots of a stage hold threshold, ratio, attack, release, makeup and mix",
	"comp.detect":    "the detector is chosen when the effect is built",
	"comp.sidechain": "the key source is fixed when the score is built",
	"ampcab.cabinet": "the cabinet is a choice of three, not a number to glide through",
	"ampcab.bypass":  "bypass is a switch",
	"chorus.voices":  "the voice count is fixed when the effect is built",
	"delay.time":     "the time is a note division or milliseconds, which one number cannot put back after a seek",
	"delay.pingpong": "ping-pong is a switch",
	"delay.highpass": "the echo high-pass has no live control on an insert",
}

// InsertKindRefusal is the refusal for an effect whose kind has no live
// controls: "effect chop is a gate, which has no live controls yet: ...".
func InsertKindRefusal(effect, kind string) string {
	noun := kindNouns[kind]
	if noun == "" {
		noun = "a " + kind
	}
	reason := fixedKindReasons[kind]
	if reason != "" {
		reason = ": " + reason
	}
	return fmt.Sprintf("effect %s is %s, which has no live controls yet%s; the live kinds are %s", effect, noun, reason, InsertLiveKinds())
}

// InsertSettingRefusal is the refusal for a setting of a live kind that is not
// a slot: "sweep.type cannot change while the score plays: ...".
func InsertSettingRefusal(effect, kind, setting string) string {
	reason := ""
	switch {
	case strings.HasPrefix(setting, "band") && kind == "eq":
		reason = "only band 1 of an EQ is live"
	case fixedSettingReasons[kind+"."+setting] != "":
		reason = fixedSettingReasons[kind+"."+setting]
	}
	if reason != "" {
		reason = ": " + reason
	}
	of := ""
	for _, k := range insertKinds {
		if k.Kind == kind && k.Of != "" {
			of = " " + k.Of
		}
	}
	return fmt.Sprintf("%s.%s cannot change while the score plays%s; the live %s settings are %s%s", effect, setting, reason, kind, insertLiveSettings(kind), of)
}

// InsertOwnerRefusal is the refusal for an effect that is inserted on more than
// one track: a live control needs one owner.
func InsertOwnerRefusal(effect string, tracks []string) string {
	return fmt.Sprintf("effect %s is inserted on tracks %s; a live control needs one owner. Declare one effect for each track", effect, joinWords(tracks))
}

// InsertMusicBusRefusal is the refusal for an effect inserted on a track and on
// the music bus.
func InsertMusicBusRefusal(effect string) string {
	return fmt.Sprintf("effect %s is also inserted on the music bus, and a live control needs the effect inserted on exactly one track or group bus and nowhere else; declare a separate effect for it", effect)
}

// InsertTwiceRefusal is the refusal for an effect that appears twice in one
// track's insert chain: its two stages would share a name.
func InsertTwiceRefusal(effect, track string) string {
	return fmt.Sprintf("effect %s appears twice in the insert chain of track %s; a live control needs each stage to be its own effect. Declare a second effect of the same kind", effect, track)
}

// InsertValueRefusal names the setting, the value with its unit, and the range
// of a value that a live insert setting refuses: "sweep.frequency = 30000Hz is
// outside 10Hz to 19845Hz". setting is how the caller names the setting.
func InsertValueRefusal(setting string, c InsertControl, value float64) string {
	d := Descriptor{Unit: c.Unit}
	return fmt.Sprintf("%s = %s is outside %s to %s", setting, ValueWithUnit(value, c.Unit), FormatBound(d, c.Min, false), FormatBound(d, c.Max, true))
}

// InsertBusOwnerRefusal is the refusal for an effect inserted on a group bus
// and on another bus or a track: a live control needs one owner. buses and
// tracks name every place that inserts it.
func InsertBusOwnerRefusal(effect string, buses, tracks []string) string {
	var places []string
	if len(buses) > 0 {
		places = append(places, pluralPlace("bus", "buses", buses))
	}
	if len(tracks) > 0 {
		places = append(places, pluralPlace("track", "tracks", tracks))
	}
	return fmt.Sprintf("effect %s is inserted on %s; a live control needs one owner. Declare one effect for each place", effect, strings.Join(places, " and on "))
}

func pluralPlace(one, many string, names []string) string {
	if len(names) == 1 {
		return one + " " + names[0]
	}
	return many + " " + joinWords(names)
}

// masterWayOut ends the refusal of a live control on a master effect. It is
// true for a native build; PortableMasterMessage replaces it for the browser
// profile, which refuses a group bus too.
const masterWayOut = "put the effect on a group bus that carries the mix (the manual's \"Move an effect over the whole mix\")"

// MasterEffectRefusal is the one sentence for a lane, a scene setting or a
// macro on a setting of an effect inserted on the master.
func MasterEffectRefusal(effect string) string {
	return "effect " + effect + " is inserted on the master, whose effects have no live controls; to move it while the song plays, " + masterWayOut
}

// PortableMasterMessage rewrites that refusal for the browser profile, where a
// group bus is no way out. Any other message comes back unchanged.
func PortableMasterMessage(message string) string {
	i := strings.Index(message, "; to move it while the song plays, "+masterWayOut)
	if i < 0 || !strings.Contains(message, "whose effects have no live controls") {
		return message
	}
	return message[:i] + "; the browser profile has no live master effects"
}
