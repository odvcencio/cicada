package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/fx"
	"m31labs.dev/cicada/project"
)

// Seat tracks in selection order and keep their relative mix. The
// named reverb is shared, so resizing a section keeps the user's room edits.
func seatingPlan(p *project.Project, tracks []string, room string, center, width, depth int) ([]edit.Intent, error) {
	if p == nil {
		return nil, fmt.Errorf("seating plan needs a project")
	}
	preset, ok := seatingReverbPresets[strings.ToLower(strings.TrimSpace(room))]
	if !ok {
		return nil, fmt.Errorf("seating plan room %q: choose booth, studio, hall or stadium", room)
	}
	if err := preset.validate(); err != nil {
		return nil, err
	}
	if center < -100 || center > 100 {
		return nil, fmt.Errorf("seating plan center must be -100 to 100 hundredths, got %d", center)
	}
	if width < 0 || width > 200 {
		return nil, fmt.Errorf("seating plan width must be 0 to 200 hundredths, got %d", width)
	}
	if depth < 0 || depth > 100 {
		return nil, fmt.Errorf("seating plan depth must be 0 to 100, got %d", depth)
	}
	// Doubled hundredths keep a half-hundredth endpoint exact.
	if len(tracks) > 1 && (2*center-width < -200 || 2*center+width > 200) {
		return nil, fmt.Errorf("reduce width or move the centre so the outer tracks stay on stage")
	}
	if len(tracks) == 0 {
		return nil, fmt.Errorf("seating plan needs at least one track")
	}

	byID := make(map[string]*project.Track, len(p.Tracks))
	for i := range p.Tracks {
		if _, exists := byID[p.Tracks[i].ID]; !exists {
			byID[p.Tracks[i].ID] = &p.Tracks[i]
		}
	}
	selected := make(map[string]bool, len(tracks))
	seats := make([]seatingSeat, 0, len(tracks))
	for _, id := range tracks {
		track, exists := byID[id]
		if id == "" || !exists {
			return nil, fmt.Errorf("seating plan track %q does not exist in this project", id)
		}
		if selected[id] {
			return nil, fmt.Errorf("seating plan track %q is listed more than once", id)
		}
		selected[id] = true
		seats = append(seats, seatingSeat{track: track})
	}
	if len(selected) > seatingMaxTracks {
		return nil, fmt.Errorf("seating plan selects %d tracks; at most %d per plan", len(selected), seatingMaxTracks)
	}

	returnName := "seat_" + preset.room
	for i := range seats {
		seat := &seats[i]
		if seat.track.Mixer.Stereo == "dual" {
			return nil, fmt.Errorf("seating plan track %q uses dual stereo pan (pan_left/pan_right); a seating plan sets balance pan", seat.track.ID)
		}
		seat.pan = seatingPanHundredths(center, width, i, len(seats))
		if seat.pan < -100 || seat.pan > 100 {
			return nil, fmt.Errorf("seating plan pan %d hundredths for track %q is outside -100 to 100", seat.pan, seat.track.ID)
		}
		if seatingTrackMuted(seat.track) {
			continue
		}
		base, err := seatingBaseLevelTenths(seat.track)
		if err != nil {
			return nil, err
		}
		seat.hasLevel = true
		// Depth attenuates the direct sound by depth/10 dB.
		// Recover the previous distance from this send. Applying the
		// same stage twice must not keep reducing the fader.
		for _, send := range seat.track.Mixer.Sends {
			if send.To == returnName && send.Level.Number != nil && send.Level.Unit == "db" {
				base += min(100, max(0, int(math.Round((*send.Level.Number+36)*10/3))))
			}
		}
		seat.levelTenths = min(60, max(-600, base-depth))
	}
	sendTenths := -360 + 3*depth
	inserted := seatingInsertedEffects(p)
	reuse, err := seatingExistingReturn(p, returnName, inserted)
	if err != nil {
		return nil, err
	}

	confirm := p.Edition == 1
	intents := make([]edit.Intent, 0, 1+3*len(seats))
	if !reuse {
		returns := seatingReverbReturnCount(p, inserted)
		if message := paramdefs.ReturnNameCollision(returnName, "reverb", returns == 0); message != "" {
			return nil, fmt.Errorf("seating plan return %q: %s", returnName, message)
		}
		if returns >= seatingMaxReverbReturns {
			return nil, fmt.Errorf("seating plan cannot add return %q: the project already has %d reverb returns, the most a score takes (%d)", returnName, returns, seatingMaxReverbReturns)
		}
		intents = append(intents, &edit.AddEffect{
			Name:           returnName,
			EffectKind:     "reverb",
			Settings:       preset.settings(),
			ConfirmUpgrade: confirm,
		})
	}
	for _, seat := range seats {
		id := seat.track.ID
		intents = append(intents, &edit.SetParam{
			Entity:         edit.EntityID("param:" + id + ".pan"),
			Value:          json.RawMessage(seatingPanText(seat.pan)),
			ConfirmUpgrade: confirm,
		})
		if seat.hasLevel {
			intents = append(intents, &edit.SetParam{
				Entity:         edit.EntityID("param:" + id + ".level"),
				Value:          seatingJSONText(seatingDBText(seat.levelTenths)),
				ConfirmUpgrade: confirm,
			})
		}
		intents = append(intents, &edit.SetParam{
			Entity:         edit.EntityID("param:" + id + ".send." + returnName),
			Value:          seatingJSONText(seatingDBText(sendTenths)),
			ConfirmUpgrade: confirm,
		})
	}
	return intents, nil
}

const (
	seatingMaxTracks          = 8
	seatingMaxReverbReturns   = 7
	seatingDefaultLevelTenths = -60
)

// seatingSeat is one resolved track of a plan, with its pan in hundredths
// and its direct level in tenths of a dB.
type seatingSeat struct {
	track       *project.Track
	pan         int
	levelTenths int
	hasLevel    bool
}

// seatingReverbPreset is one curated room. Decay, damp, highpass and
// predelay are the source units the reverb settings take (ms and Hz);
// size and mix are plain ratios.
type seatingReverbPreset struct {
	room       string
	size       float64
	decayMS    int
	dampHz     int
	highpassHz int
	predelayMS int
	mix        float64
}

var seatingReverbPresets = map[string]seatingReverbPreset{
	"booth":   {room: "booth", size: 0.5, decayMS: 400, dampHz: 4000, highpassHz: 180, predelayMS: 0, mix: 1},
	"studio":  {room: "studio", size: 0.9, decayMS: 1400, dampHz: 8000, highpassHz: 120, predelayMS: 10, mix: 1},
	"hall":    {room: "hall", size: 1.2, decayMS: 3800, dampHz: 10000, highpassHz: 100, predelayMS: 25, mix: 1},
	"stadium": {room: "stadium", size: 1.5, decayMS: 7500, dampHz: 13000, highpassHz: 70, predelayMS: 40, mix: 1},
}

// validate holds a preset to the ranges the reverb itself supports, so a
// curated room can never be written outside them.
func (preset seatingReverbPreset) validate() error {
	params := fx.ReverbParams{
		Size:       preset.size,
		DecaySec:   float64(preset.decayMS) / 1000,
		DampHz:     float64(preset.dampHz),
		HighpassHz: float64(preset.highpassHz),
		PredelayMs: float64(preset.predelayMS),
		Mix:        preset.mix,
	}
	if err := params.Validate(); err != nil {
		return fmt.Errorf("seating plan room %q preset is outside the supported reverb ranges: %w", preset.room, err)
	}
	return nil
}

// settings encodes the preset as AddEffect settings: plain numbers for
// the ratios, unit literals for the rest, as the mixer writer takes them.
func (preset seatingReverbPreset) settings() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"size":     json.RawMessage(strconv.FormatFloat(preset.size, 'f', -1, 64)),
		"decay":    seatingJSONText(fmt.Sprintf("%dms", preset.decayMS)),
		"damp":     seatingJSONText(fmt.Sprintf("%dHz", preset.dampHz)),
		"highpass": seatingJSONText(fmt.Sprintf("%dHz", preset.highpassHz)),
		"predelay": seatingJSONText(fmt.Sprintf("%dms", preset.predelayMS)),
		"mix":      json.RawMessage(strconv.FormatFloat(preset.mix, 'f', -1, 64)),
	}
}

func seatingPanHundredths(center, width, index, count int) int {
	if count < 2 {
		return center
	}
	return center + int(math.Round(float64(width)*(float64(index)/float64(count-1)-.5)))
}
func seatingPanText(n int) string { return strconv.FormatFloat(float64(n)/100, 'f', -1, 64) }
func seatingDBText(n int) string  { return strconv.FormatFloat(float64(n)/10, 'f', -1, 64) + "dB" }

func seatingJSONText(text string) json.RawMessage {
	raw, _ := json.Marshal(text)
	return raw
}

func seatingTrackMuted(track *project.Track) bool {
	if track.Mixer.Mute {
		return true
	}
	return track.Mixer.Level != nil && track.Mixer.Level.Text == "off"
}

// seatingBaseLevelTenths is the track's current fader in tenths of a
// dB: an explicit Level wins, then GainDB, then — for a mixer carrying
// neither, as a hand-built track does — the -6dB default a lowered
// track's fader reads when nothing sets it.
func seatingBaseLevelTenths(track *project.Track) (int, error) {
	db := track.Mixer.GainDB
	if level := track.Mixer.Level; level != nil && level.Number != nil {
		db = *level.Number
	} else if db == 0 {
		db = float64(seatingDefaultLevelTenths) / 10
	}
	if math.IsNaN(db) || math.IsInf(db, 0) {
		return 0, fmt.Errorf("seating plan track %q level is not a finite number", track.ID)
	}
	return int(math.Round(db * 10)), nil
}

// seatingInsertedEffects collects every effect name held in an insert
// chain: tracks, buses and the master, both the ordered chain and the
// legacy single insert.
func seatingInsertedEffects(p *project.Project) map[string]bool {
	inserted := make(map[string]bool)
	add := func(mixer project.Mixer) {
		for _, name := range mixer.Inserts {
			inserted[name] = true
		}
		if mixer.Insert != "" && mixer.Insert != "none" {
			inserted[mixer.Insert] = true
		}
	}
	for _, track := range p.Tracks {
		add(track.Mixer)
	}
	for _, bus := range p.Buses {
		add(bus.Mixer)
	}
	if p.Master != nil {
		add(p.Master.Mixer)
	}
	return inserted
}

func seatingEffectKind(effect project.Effect) string {
	if effect.Kind != "" {
		return effect.Kind
	}
	return effect.ID
}

// seatingReverbReturnCount counts the distinct reverb effects no chain
// inserts: the returns already holding slots.
func seatingReverbReturnCount(p *project.Project, inserted map[string]bool) int {
	returns := make(map[string]bool)
	for _, effect := range p.Effects {
		if seatingEffectKind(effect) == "reverb" && !inserted[effect.ID] {
			returns[effect.ID] = true
		}
	}
	return len(returns)
}

func seatingExistingReturn(p *project.Project, name string, inserted map[string]bool) (bool, error) {
	switch name {
	case "music", "sfx", "master":
		return false, fmt.Errorf("seating plan return %q is a reserved mixer name", name)
	}
	for _, track := range p.Tracks {
		if track.ID == name {
			return false, fmt.Errorf("seating plan return %q already names a track", name)
		}
	}
	for _, bus := range p.Buses {
		if bus.ID == name {
			return false, fmt.Errorf("seating plan return %q already names a bus", name)
		}
	}
	for _, effect := range p.Effects {
		if effect.ID != name {
			continue
		}
		kind := seatingEffectKind(effect)
		if kind != "reverb" {
			return false, fmt.Errorf("seating plan return %q already names a %s effect, not a reverb return", name, kind)
		}
		if inserted[name] {
			return false, fmt.Errorf("seating plan return %q is a reverb inserted on a track, bus or master, not a send return", name)
		}
		return true, nil
	}
	if inserted[name] {
		return false, fmt.Errorf("seating plan return %q is inserted on a track, bus or master, not a send return", name)
	}
	return false, nil
}
