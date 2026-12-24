package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/taproot/walk"
	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/filetarget"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/dsp/detmath"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

type mixerLineRange = edits.LineRange

type mixerField struct {
	Path        string               `json:"path"`
	Address     string               `json:"address,omitempty"`
	Value       any                  `json:"value"`
	SourceValue string               `json:"sourceValue,omitempty"`
	Descriptor  paramdefs.Descriptor `json:"descriptor"`
	Choices     []string             `json:"choices,omitempty"`
	SourceRange mixerLineRange       `json:"sourceRange"`
	Supported   bool                 `json:"supported"`
	Reason      string               `json:"reason,omitempty"`
}

type mixerSendView struct {
	Path        string               `json:"path"`
	Address     string               `json:"address,omitempty"`
	To          string               `json:"to"`
	Kind        string               `json:"kind"`
	Level       string               `json:"level"`
	Value       any                  `json:"value"`
	Pre         bool                 `json:"pre"`
	Descriptor  paramdefs.Descriptor `json:"descriptor"`
	SourceRange mixerLineRange       `json:"sourceRange"`
	Supported   bool                 `json:"supported"`
	Reason      string               `json:"reason,omitempty"`
}

type mixerStripView struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Kind        string                `json:"kind"`
	SourceKind  string                `json:"sourceKind,omitempty"`
	Meter       string                `json:"meter"`
	SourceRange mixerLineRange        `json:"sourceRange"`
	Fields      map[string]mixerField `json:"fields"`
	Sends       []mixerSendView       `json:"sends,omitempty"`
	Inserts     []string              `json:"inserts"`
	InsertPath  string                `json:"insertPath"`
	InsertAddr  string                `json:"insertAddress,omitempty"`
	InsertOK    bool                  `json:"insertSupported"`
	InsertWhy   string                `json:"insertReason,omitempty"`
	RouteReason string                `json:"routeReason,omitempty"`
}

type mixerReturnView struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Kind        string         `json:"kind"`
	Meter       string         `json:"meter"`
	SourceRange mixerLineRange `json:"sourceRange"`
	Fields      []mixerField   `json:"fields"`
}

type studioMixerView struct {
	Revision  string                 `json:"revision"`
	Edition   int                    `json:"edition"`
	Tempo     float64                `json:"tempo"`
	Tracks    []mixerStripView       `json:"tracks"`
	Buses     []mixerStripView       `json:"buses"`
	Returns   []mixerReturnView      `json:"returns"`
	Master    mixerStripView         `json:"master"`
	Effects   []mixerReturnView      `json:"effects"`
	Registry  json.RawMessage        `json:"registry"`
	Addresses []project.ParamAddress `json:"addresses"`
}

func (s *studio) mixerState(w http.ResponseWriter, _ *http.Request) {
	start := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := studioRecoveryConflict(s.path); err != nil {
		studioJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	source, err := os.ReadFile(s.path)
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	// The revision-keyed compile snapshot is the one parse behind this
	// view: a warm entry serves the cached mixer view without recompiling
	// or rebuilding, and a miss compiles once and builds from that project.
	compileStart := time.Now()
	snap := s.compiledSnapshot(source, false)
	compileDur := time.Since(compileStart)
	if snap.parseErr != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": snap.parseErr.Error()})
		return
	}
	buildStart := time.Now()
	var view studioMixerView
	if snap.mixerView != nil {
		view = *snap.mixerView
	} else {
		built, err := buildStudioMixerViewWithProject(s.path, source, snap.project)
		if err != nil {
			studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		view = built
		cached := built
		snap.mixerView = &cached
	}
	buildDur := time.Since(buildStart)
	w.Header().Set("Server-Timing", fmt.Sprintf("compile;dur=%.3f, build;dur=%.3f, total;dur=%.3f",
		timingMillis(compileDur), timingMillis(buildDur), timingMillis(time.Since(start))))
	studioJSON(w, http.StatusOK, view)
}

func (s *studio) editMixer(w http.ResponseWriter, r *http.Request) {
	edit, ok := studioRequest(w, r)
	if !ok {
		return
	}
	if edit.Action == "vocal-chain" {
		s.addVocalChain(w, edit)
		return
	}
	if edit.Action == "amp-chain" {
		s.applyAmpChain(w, edit)
		return
	}
	if edit.Action == "add-bus" || edit.Action == "remove-bus" {
		if edit.Action == "add-bus" {
			if _, _, err := scoreEdition(s.path); err != nil {
				studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			sourceEdition, err := mixerSourceEdition(s.path)
			if err != nil {
				studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			if sourceEdition == 1 && !edit.ConfirmUpgrade {
				studioJSON(w, http.StatusConflict, map[string]any{
					"code":            "CICADA-VERSION",
					"error":           "This score uses edition 1. Upgrade to edition 2 to save mixer changes?",
					"upgradeRequired": true,
				})
				return
			}
			name := edit.Name
			if name == "" {
				name = edit.Bus
			}
			intent := &edits.AddBus{Name: name, Out: edit.Out, Level: edit.Level, ConfirmUpgrade: edit.ConfirmUpgrade}
			s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{intent}}, edits.ParamWriterMixer, nil)
			return
		}
		bus := edit.Bus
		if bus == "" {
			bus = edit.Name
		}
		intent := &edits.RemoveBus{Bus: bus}
		s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{intent}}, edits.ParamWriterMixer, nil)
		return
	}
	if edit.Path == "" || len(edit.Value) == 0 {
		studioJSON(w, http.StatusBadRequest, map[string]any{"error": "mixer path and value are required"})
		return
	}

	editionNumber, _, err := scoreEdition(s.path)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	sourceEdition, err := mixerSourceEdition(s.path)
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
		return
	}
	if sourceEdition == 1 && !edit.ConfirmUpgrade {
		studioJSON(w, http.StatusConflict, map[string]any{
			"code":            "CICADA-VERSION",
			"error":           "This score uses edition 1. Upgrade to edition 2 to save mixer changes?",
			"upgradeRequired": true,
		})
		return
	}
	_ = editionNumber // scoreEdition also verifies the project manifest.

	// The route pins the mixer writer, so an unsupported owner or field keeps
	// the mixer writer's error text.
	intent := &edits.SetParam{Entity: edits.EntityID("param:" + edit.Path), Value: edit.Value, ConfirmUpgrade: edit.ConfirmUpgrade}
	s.applyIntents(w, edit, edits.Envelope{Intents: []edits.Intent{intent}}, edits.ParamWriterMixer, nil)
}

func mixerSourceEdition(path string) (int, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	score, diagnostics, parseErr := parseScoreForPath(path, source)
	if parseErr != nil {
		return 0, parseErr
	}
	if score == nil || hasDiagnosticErrors(diagnostics) {
		return 0, fmt.Errorf("score must validate before mixer edits")
	}
	return score.Version, nil
}

func buildStudioMixerView(path string, source []byte) (studioMixerView, error) {
	semantic, err := compileStudioSource(path, source)
	if err != nil {
		return studioMixerView{}, err
	}
	return buildStudioMixerViewWithProject(path, source, semantic)
}

// buildStudioMixerViewWithProject builds the mixer view from a semantic
// project the caller already compiled (the studio compile snapshot), so a
// mixer read never parses the score a second time.
func buildStudioMixerViewWithProject(path string, source []byte, semantic *project.Project) (studioMixerView, error) {
	if semantic == nil {
		compiled, err := compileStudioSource(path, source)
		if err != nil {
			return studioMixerView{}, err
		}
		semantic = compiled
	}
	score, diagnostics, err := parseScoreForPath(path, source)
	if err != nil {
		return studioMixerView{}, err
	}
	if hasDiagnosticErrors(diagnostics) {
		return studioMixerView{}, fmt.Errorf("score must validate before the Mix view can load")
	}
	score, diagnostics = notation.ResolvePresets(score)
	if hasDiagnosticErrors(diagnostics) {
		return studioMixerView{}, fmt.Errorf("invalid presets: %v", diagnostics)
	}
	root, walker, err := notation.ParseTree(source)
	if err != nil {
		return studioMixerView{}, err
	}
	ranges := mixerSourceRanges(source, root, walker)
	addresses := project.ParamAddresses(semantic)
	addressIndex := buildMixerAddressIndex(addresses)
	addressValues := make(map[string]any, len(addresses))
	for _, address := range addresses {
		addressValues[address.Address] = address.Value
	}

	view := studioMixerView{
		Revision: studioRevision(source), Edition: score.Version, Tempo: float64(semantic.TempoMilli) / 1000,
		Tracks: []mixerStripView{}, Buses: []mixerStripView{}, Returns: []mixerReturnView{}, Effects: []mixerReturnView{},
		Addresses: addresses, Registry: json.RawMessage(project.ParamsJSON()),
	}
	var groupBuses []notation.Bus
	var groupBusIDs []string
	for _, bus := range score.Buses {
		if bus.Name != "music" && bus.Name != "sfx" {
			groupBuses = append(groupBuses, bus)
			groupBusIDs = append(groupBusIDs, bus.Name)
		}
	}
	trackOutChoices := append([]string{"music", "sfx"}, groupBusIDs...)
	for _, track := range score.Tracks {
		strip := mixerStripView{ID: track.Name, Name: track.Name, Kind: "track", SourceKind: track.Kind, Meter: track.Name, SourceRange: ranges[track.Name], Fields: map[string]mixerField{}, Sends: []mixerSendView{}, Inserts: sourceInsertNames(track.Params), InsertPath: track.Name + ".insert", InsertOK: true}
		for _, field := range []string{"level", "pan", "mute", "solo", "insert", "out"} {
			descriptorID := trackMixerDescriptor(field)
			apiAddress := mixerAddressFromIndex(addressIndex, track.Name, descriptorID, "track")
			descriptor, found := project.LookupParamDescriptor(descriptorID)
			if !found {
				continue
			}
			value := addressValues[apiAddress]
			if value == nil {
				value = defaultMixerAddressValue(descriptor)
			}
			value = mixerSourceAddressValue(field, trackMixerSourceText(track.Params, field), value)
			if field == "out" {
				value = trackMixerSourceValue(track.Params, "out", addressValues[apiAddress])
			}
			sourceValue := trackMixerSourceText(track.Params, field)
			fieldPath := track.Name + "." + field
			control := mixerField{Path: fieldPath, Address: apiAddress, Value: value, SourceValue: sourceValue, Descriptor: descriptor, SourceRange: ranges[fieldPath], Supported: true}
			if field == "out" {
				control.Choices = append([]string(nil), trackOutChoices...)
			}
			control.Supported, control.Reason = mixerFieldCapability("track", track.Name, field, sourceValue, score)
			strip.Fields[field] = control
		}
		strip.InsertAddr = strip.Fields["insert"].Address
		strip.InsertOK, strip.InsertWhy = mixerInsertCapability("track", track.Name, strip.Inserts, score)
		strip.Sends = buildMixerSends(track.Name, track.Params, semantic, score, addressIndex, addressValues, ranges, true)
		view.Tracks = append(view.Tracks, strip)
	}

	busSource := map[string][]notation.Param{}
	for _, bus := range score.Buses {
		busSource[bus.Name] = bus.Params
	}
	for _, busID := range []string{"music", "sfx"} {
		params := busSource[busID]
		strip := mixerStripView{ID: busID, Name: busID, Kind: "bus", Meter: busID, SourceRange: ranges[busID], Fields: map[string]mixerField{}, Inserts: sourceInsertNames(params), InsertPath: busID + ".insert"}
		for _, field := range []string{"level", "pan", "mute", "solo", "insert", "out", "send.delay", "send.reverb"} {
			descriptorID := "mix.bus." + field
			apiAddress := mixerAddressFromIndex(addressIndex, busID, descriptorID, "bus")
			descriptor, found := project.LookupParamDescriptor(descriptorID)
			if !found {
				continue
			}
			if field == "level" || field == "pan" {
				descriptor.Live, descriptor.Automatable = false, false
				apiAddress = ""
			}
			fieldPath := busID + "." + field
			sourceName := strings.Split(field, ".")[0]
			sourceValue := trackMixerSourceText(params, sourceName)
			value := addressValues[apiAddress]
			if value == nil {
				value = defaultMixerAddressValue(descriptor)
			}
			value = mixerSourceAddressValue(sourceName, sourceValue, value)
			control := mixerField{Path: fieldPath, Address: apiAddress, Value: value, SourceValue: sourceValue, Descriptor: descriptor, SourceRange: ranges[fieldPath]}
			if field == "level" {
				if busID == "music" {
					control.Choices = []string{"-3dB", "off"}
				} else {
					control.Choices = []string{"off"}
				}
			}
			control.Supported, control.Reason = mixerFieldCapability("bus", busID, field, sourceValue, score)
			strip.Fields[field] = control
		}
		strip.InsertAddr = strip.Fields["insert"].Address
		strip.InsertOK, strip.InsertWhy = mixerInsertCapability("bus", busID, strip.Inserts, score)
		view.Buses = append(view.Buses, strip)
	}
	semanticBuses := map[string]project.Bus{}
	for _, bus := range semantic.Buses {
		semanticBuses[bus.ID] = bus
	}
	for _, bus := range groupBuses {
		busModel, hasBusModel := semanticBuses[bus.Name]
		strip := mixerStripView{ID: bus.Name, Name: bus.Name, Kind: "bus", Meter: bus.Name, SourceRange: ranges[bus.Name], Fields: map[string]mixerField{}, Sends: []mixerSendView{}, Inserts: sourceInsertNames(bus.Params), InsertPath: bus.Name + ".insert"}
		for _, field := range []string{"level", "pan", "mute", "solo", "insert", "out"} {
			descriptor, found := project.LookupParamDescriptor("mix.bus." + field)
			if !found {
				continue
			}
			if field == "level" {
				descriptor.Default = 0
				descriptor.Off = true
			}
			fieldPath := bus.Name + "." + field
			sourceValue := trackMixerSourceText(bus.Params, field)
			var value any
			switch field {
			case "level":
				if sourceValue == "off" {
					value = "off"
				} else if hasBusModel {
					value = busModel.Mixer.GainDB
				} else {
					value = 0.0
				}
			case "pan":
				if hasBusModel {
					value = busModel.Mixer.Pan
				} else {
					value = 0.0
				}
			case "mute", "solo":
				value = false
			case "insert":
				value = "none"
				if len(strip.Inserts) > 0 {
					value = strings.Join(strip.Inserts, " -> ")
				}
			case "out":
				value = "music"
				if sourceValue != "" {
					value = sourceValue
				} else if hasBusModel && busModel.Mixer.Out != nil {
					value = *busModel.Mixer.Out
				}
			}
			control := mixerField{Path: fieldPath, Value: value, SourceValue: sourceValue, Descriptor: descriptor, SourceRange: ranges[fieldPath]}
			if field == "level" || field == "pan" {
				control.Address = mixerAddressFromIndex(addressIndex, bus.Name, "mix.bus."+field, "bus")
			}
			if field == "out" {
				control.Choices = groupBusOutChoices(bus.Name, score.Buses)
			}
			control.Supported, control.Reason = mixerFieldCapability("bus", bus.Name, field, sourceValue, score)
			strip.Fields[field] = control
		}
		strip.InsertOK, strip.InsertWhy = mixerInsertCapability("bus", bus.Name, strip.Inserts, score)
		strip.Sends = buildMixerSends(bus.Name, bus.Params, semantic, score, addressIndex, addressValues, ranges, false)
		view.Buses = append(view.Buses, strip)
	}

	masterParams := score.Master
	view.Master = mixerStripView{ID: "master", Name: "Master", Kind: "master", Meter: "master", SourceRange: ranges["master"], Fields: map[string]mixerField{}, Inserts: sourceInsertNames(masterParams), InsertPath: "master.insert"}
	for _, field := range []string{"level", "pan", "mute", "solo", "insert", "out", "send.delay", "send.reverb"} {
		descriptorID := "mix.master." + field
		apiAddress := mixerAddressFromIndex(addressIndex, "master", descriptorID, "master")
		descriptor, found := project.LookupParamDescriptor(descriptorID)
		if !found {
			continue
		}
		fieldPath := "master." + field
		sourceName := strings.Split(field, ".")[0]
		sourceValue := trackMixerSourceText(masterParams, sourceName)
		value := addressValues[apiAddress]
		if value == nil {
			value = defaultMixerAddressValue(descriptor)
		}
		value = mixerSourceAddressValue(sourceName, sourceValue, value)
		control := mixerField{Path: fieldPath, Address: apiAddress, Value: value, SourceValue: sourceValue, Descriptor: descriptor, SourceRange: ranges[fieldPath]}
		control.Supported, control.Reason = mixerFieldCapability("master", "master", field, sourceValue, score)
		view.Master.Fields[field] = control
	}
	view.Master.InsertAddr = view.Master.Fields["insert"].Address
	view.Master.InsertOK, view.Master.InsertWhy = mixerInsertCapability("master", "master", view.Master.Inserts, score)

	reverbMetered := false
	for _, effect := range score.Effects {
		isTrackInsert := project.TrackHasInsert(semantic, effect.Name)
		isBusInsert := project.GroupBusHasInsert(semantic, effect.Name)
		isMasterInsert := project.MasterHasInsert(semantic, effect.Name)
		inline := isTrackInsert || isBusInsert || isMasterInsert
		meter := ""
		if !inline {
			if effect.Kind == "delay" || effect.Kind == "tape" {
				meter = "a"
			} else if effect.Kind == "reverb" && !reverbMetered {
				// The engine meters return slot B, the first reverb. Later reverbs
				// (slots C to H) have no meter yet.
				meter, reverbMetered = "b", true
			}
		}
		strip := mixerReturnView{ID: effect.Name, Name: effect.Name, Kind: effect.Kind, Meter: meter, SourceRange: ranges[effect.Name], Fields: []mixerField{}}
		var effectAddresses []project.ParamAddress
		for _, address := range addresses {
			if strings.HasPrefix(address.Address, effect.Name+".") {
				effectAddresses = append(effectAddresses, address)
			}
		}
		if len(effectAddresses) == 0 && (isTrackInsert || isBusInsert) {
			effectAddresses = project.EffectParamFields(semantic, effect.Name)
		} else if isTrackInsert || isBusInsert {
			// The live settings of an effect on a track list the track's own row, and
			// those of an effect on a group bus the bus's slot row.
			// The strip still shows the effect's other settings, in their order.
			effectAddresses = mergeInsertAddresses(shownEffectFields(semantic, effect), effectAddresses)
		}
		for _, address := range effectAddresses {
			descriptor, found := lookupEffectDescriptor(address.Param)
			if !found {
				continue
			}
			if paramdefs.IsInsertSlot(descriptor) {
				// A slot row carries the setting of the effect at its stage: show
				// that setting's own unit and range.
				if stage, control, ok := engine.InsertSlotOf(kernelParamID(address.Param)); ok {
					build := paramdefs.InsertSlotDescriptor
					if paramdefs.IsInsertBusSlot(descriptor) {
						build = paramdefs.InsertBusSlotDescriptor
					}
					if slot, ok := build(effect.Kind, stage, control); ok {
						slot.Source = strings.TrimPrefix(address.Address, effect.Name+".")
						if def, ok := project.InsertSlotDefault(semantic, effect.Name, slot.Source); ok {
							slot.Default = def // a reset writes what the effect plays unwritten
						}
						descriptor = slot
					}
				}
			}
			liveAddress := address.Address
			if isTrackInsert || isBusInsert {
				if _, resolveErr := project.ResolveParameterPath(semantic, address.Address); resolveErr != nil {
					descriptor.Live, descriptor.Automatable = false, false
				}
			}
			if !descriptor.Live {
				liveAddress = ""
			}
			field := strings.TrimPrefix(address.Address, effect.Name+".")
			fieldPath := effect.Name + "." + field
			control := mixerField{
				Path: fieldPath, Address: liveAddress, Value: address.Value,
				SourceValue: trackMixerSourceText(effect.Params, descriptor.Source), Descriptor: descriptor,
				SourceRange: ranges[fieldPath], Supported: true,
			}
			if descriptor.ID == "fx.comp.sidechain" {
				configureSidechainField(&control, effect.Name, score, isTrackInsert, isBusInsert, true)
			} else if descriptor.ID == "fx.eq.sidechain" {
				if !isTrackInsert && !isBusInsert {
					control.Supported = false
					control.Value = "none"
				} else {
					configureSidechainField(&control, effect.Name, score, isTrackInsert, isBusInsert, false)
				}
			}
			strip.Fields = append(strip.Fields, control)
		}
		view.Effects = append(view.Effects, strip)
		if !inline && (effect.Kind == "delay" || effect.Kind == "tape" || effect.Kind == "reverb") {
			view.Returns = append(view.Returns, strip)
		}
	}
	return view, nil
}

// shownEffectFields lists the settings a strip shows for an effect inserted on
// a track: the registry's settings of its kind, or every setting the effect
// takes when the registry has none of its kind (an amp). It is the list the
// strip showed before the live settings became track rows.
func shownEffectFields(p *project.Project, effect notation.Effect) []project.ParamAddress {
	all := project.EffectParamFields(p, effect.Name)
	registryRows := false
	for _, row := range paramdefs.Registry {
		registryRows = registryRows || strings.HasPrefix(row.ID, "fx."+effect.Kind+".")
	}
	if !registryRows {
		return all
	}
	var shown []project.ParamAddress
	for _, field := range all {
		if _, ok := project.LookupParamDescriptor(field.Param); ok {
			shown = append(shown, field)
		}
	}
	return shown
}

// mergeInsertAddresses lays the live addresses of an effect over the list of
// all its settings, keeping the list's order and the displayed value of a
// setting whose live address has none (a compressor's automatic makeup).
func mergeInsertAddresses(all, live []project.ParamAddress) []project.ParamAddress {
	byAddress := make(map[string]project.ParamAddress, len(live))
	for _, a := range live {
		byAddress[a.Address] = a
	}
	merged := make([]project.ParamAddress, 0, len(all)+len(live))
	for _, field := range all {
		if a, ok := byAddress[field.Address]; ok {
			if a.Value == nil {
				a.Value = field.Value
			}
			merged = append(merged, a)
			delete(byAddress, field.Address)
			continue
		}
		merged = append(merged, field)
	}
	for _, a := range live {
		if _, left := byAddress[a.Address]; left {
			merged = append(merged, a)
		}
	}
	return merged
}

func kernelParamID(name string) kernel.ParamID {
	id, _ := kernel.FindParam(name)
	return id
}

func lookupEffectDescriptor(id string) (paramdefs.Descriptor, bool) {
	if descriptor, found := project.LookupParamDescriptor(id); found {
		return descriptor, true
	}
	for _, descriptor := range paramdefs.HostOnly {
		if descriptor.ID == id {
			return descriptor, true
		}
	}
	return paramdefs.Descriptor{}, false
}

func configureSidechainField(control *mixerField, effectName string, score *notation.Score, isTrackInsert, isBusInsert, allowBuses bool) {
	owners := map[string]bool{}
	if isTrackInsert {
		for _, track := range score.Tracks {
			for _, name := range sourceInsertNames(track.Params) {
				if name == effectName {
					owners[track.Name] = true
					break
				}
			}
		}
	}
	choices := []string{"none"}
	for _, track := range score.Tracks {
		if !owners[track.Name] {
			choices = append(choices, track.Name)
		}
	}
	if allowBuses && !isTrackInsert && !isBusInsert {
		choices = append(choices, "music", "sfx")
		if control.SourceValue == "" {
			control.Value = "music"
		} else {
			control.Value = control.SourceValue
		}
	} else {
		if control.SourceValue == "" {
			control.Value = "none"
		} else {
			control.Value = control.SourceValue
		}
	}
	control.Choices = choices
}

func buildMixerSends(owner string, params []notation.Param, semantic *project.Project, score *notation.Score, addressIndex map[mixerAddrKey]string, addressValues map[string]any, ranges map[string]mixerLineRange, isTrack bool) []mixerSendView {
	var sends []mixerSendView
	for _, param := range params {
		if param.Name != "send" {
			continue
		}
		fx := findNotationEffect(score, param.Target)
		kind := "unknown"
		address, descriptorID := "", ""
		if fx != nil {
			kind = fx.Kind
			if kind == "delay" || kind == "tape" {
				descriptorID = "mix.send_a"
			} else if kind == "reverb" {
				descriptorID = "mix.send_b"
			}
		}
		descriptor, found := project.LookupParamDescriptor(descriptorID)
		if !found {
			continue
		}
		if isTrack {
			address = mixerAddressFromIndex(addressIndex, owner, descriptorID, "track")
		}
		// mix.send_b is the send to the first reverb (return slot B). A send
		// to a later reverb (slots C to H) or from a group bus has no live
		// address yet, so its knob previews nothing and shows the level the
		// source writes; a commit still edits the source.
		laterReverb := kind == "reverb" && param.Target != project.FirstReverbName(semantic)
		if laterReverb {
			address = ""
		}
		controlPath := owner + ".send." + param.Target
		liveValue := addressValues[address]
		if liveValue == nil || laterReverb || !isTrack {
			liveValue = mixerSendAddressValue(param.Value)
		}
		control := mixerSendView{Path: controlPath, Address: address, To: param.Target, Kind: kind, Level: param.Value, Value: liveValue, Pre: param.Pre, Descriptor: descriptor, SourceRange: ranges[controlPath]}
		control.Supported, control.Reason = mixerSendCapabilityParams(params, param.Target, kind, score)
		sends = append(sends, control)
	}
	return sends
}

func trackMixerDescriptor(field string) string {
	switch field {
	case "level":
		return "mix.gain"
	case "pan":
		return "mix.pan"
	case "mute":
		return "mix.mute"
	case "solo":
		return "mix.solo"
	case "insert":
		return "mix.insert"
	case "out":
		return "mix.bus"
	}
	return ""
}

// mixerAddrKey is the O(1) lookup key for a param address: the owner name
// (track, bus or master), the descriptor parameter id, and the scope the
// address query used ("track", "bus" or "master").
type mixerAddrKey struct {
	owner, parameter, scope string
}

// buildMixerAddressIndex indexes addresses for mixerAddressFor-equivalent
// lookups, preserving its exact first-match semantics: a track-scope query
// matches the first address whose Track is the owner and whose Param is the
// parameter; any other scope matches the first address with no Track whose
// Address begins owner+".". Non-track addresses therefore answer to the
// canonical "bus" and "master" scopes (and the normalized empty scope),
// as every non-track scope answers alike in mixerAddressFor.
func buildMixerAddressIndex(addresses []project.ParamAddress) map[mixerAddrKey]string {
	index := make(map[mixerAddrKey]string, len(addresses))
	insert := func(key mixerAddrKey, address string) {
		if _, present := index[key]; !present {
			index[key] = address
		}
	}
	for _, address := range addresses {
		insert(mixerAddrKey{owner: address.Track, parameter: address.Param, scope: "track"}, address.Address)
		if address.Track != "" {
			continue
		}
		dot := strings.Index(address.Address, ".")
		if dot <= 0 {
			continue
		}
		owner := address.Address[:dot]
		for _, scope := range []string{"bus", "master", ""} {
			insert(mixerAddrKey{owner: owner, parameter: address.Param, scope: scope}, address.Address)
		}
	}
	return index
}

// mixerAddressFromIndex is the O(1) form of mixerAddressFor over an index
// from buildMixerAddressIndex.
func mixerAddressFromIndex(index map[mixerAddrKey]string, owner, parameter, scope string) string {
	if address, ok := index[mixerAddrKey{owner: owner, parameter: parameter, scope: scope}]; ok {
		return address
	}
	if scope != "track" {
		return index[mixerAddrKey{owner: owner, parameter: parameter, scope: ""}]
	}
	return ""
}

func mixerAddressFor(addresses []project.ParamAddress, owner, parameter, scope string) string {
	for _, address := range addresses {
		if address.Param != parameter {
			continue
		}
		if scope == "track" && address.Track == owner {
			return address.Address
		}
		if scope != "track" && address.Track == "" && strings.HasPrefix(address.Address, owner+".") {
			return address.Address
		}
	}
	return ""
}

func defaultMixerAddressValue(descriptor paramdefs.Descriptor) any {
	if descriptor.Curve == "enum" && descriptor.Default >= 0 && descriptor.Default < float64(len(descriptor.Values)) {
		return descriptor.Values[int(descriptor.Default)]
	}
	return descriptor.Default
}

func mixerSourceAddressValue(field, sourceValue string, fallback any) any {
	if field != "mute" && field != "solo" {
		return fallback
	}
	switch sourceValue {
	case "on", "true":
		return true
	case "off", "false":
		return false
	default:
		return fallback
	}
}

func mixerSendAddressValue(sourceValue string) float64 {
	if strings.HasSuffix(strings.ToLower(sourceValue), "db") {
		number, err := strconv.ParseFloat(sourceValue[:len(sourceValue)-2], 64)
		if err == nil {
			return detmath.Pow(10, number/20)
		}
	}
	number, _ := strconv.ParseFloat(sourceValue, 64)
	return number
}

func trackMixerSourceValue(params []notation.Param, name string, fallback any) any {
	value := trackMixerSourceText(params, name)
	if value != "" {
		return value
	}
	return fallback
}

func sourceInsertNames(params []notation.Param) []string {
	value := trackMixerSourceText(params, "insert")
	if value == "" || value == "none" {
		return []string{}
	}
	var names []string
	for _, part := range strings.Fields(value) {
		if part != "->" {
			names = append(names, part)
		}
	}
	return names
}

func mixerSourceRanges(source []byte, root *gts.Node, walker *walk.Walker) map[string]mixerLineRange {
	ranges := map[string]mixerLineRange{}
	for i := 0; i < root.NamedChildCount(); i++ {
		decl := root.NamedChild(i)
		kind := walker.Type(decl)
		owner := ""
		switch kind {
		case "track_decl", "bus_decl", "fx_decl":
			owner = walker.Text(walker.Field(decl, "name"))
		case "master_decl":
			owner = "master"
		default:
			continue
		}
		ranges[owner] = sourceRangeAt(source, int(decl.StartByte()), int(decl.EndByte()))
		for j := 0; j < decl.NamedChildCount(); j++ {
			child := decl.NamedChild(j)
			fieldNode := child
			if kind != "fx_decl" {
				if walker.Type(child) != "mix_setting" || child.NamedChildCount() == 0 {
					continue
				}
				fieldNode = child.NamedChild(0)
			}
			switch walker.Type(fieldNode) {
			case "param_decl":
				name := walker.Text(walker.Field(fieldNode, "name"))
				ranges[owner+"."+name] = sourceRangeAt(source, int(child.StartByte()), int(child.EndByte()))
			case "send_decl":
				target := walker.Text(walker.Field(fieldNode, "to"))
				ranges[owner+".send."+target] = sourceRangeAt(source, int(child.StartByte()), int(child.EndByte()))
			}
		}
	}
	return ranges
}

func mixerFieldCapability(kind, owner, field, sourceValue string, score *notation.Score) (bool, string) {
	unsupported := func(reason string) (bool, string) { return false, "CICADA-UNSUPPORTED: " + reason }
	switch kind {
	case "track":
		switch {
		case field == "level" || field == "pan" || field == "mute" || field == "solo":
			return true, ""
		case field == "insert":
			return mixerInsertCapability("track", owner, sourceInsertNames(trackParams(score, owner)), score)
		case field == "out":
			if sourceValue != "" && sourceValue != "music" && sourceValue != "sfx" {
				foundBus := false
				for _, bus := range score.Buses {
					if bus.Name == sourceValue {
						foundBus = true
						break
					}
				}
				if !foundBus {
					return unsupported("output bus " + sourceValue + " is not implemented")
				}
			}
			return true, ""
		default:
			return unsupported("track setting " + field + " is not implemented")
		}
	case "bus":
		if owner != "music" && owner != "sfx" {
			switch {
			case field == "level" || field == "pan":
				return true, ""
			case field == "out":
				if sourceValue != "" && sourceValue != "music" && sourceValue != "master" {
					foundBus := false
					for _, bus := range score.Buses {
						if bus.Name != "music" && bus.Name != "sfx" && bus.Name != owner && bus.Name == sourceValue {
							foundBus = true
							break
						}
					}
					if !foundBus {
						return unsupported("bus " + owner + " output routing is not implemented")
					}
				}
				return true, ""
			case field == "insert":
				return mixerInsertCapability("bus", owner, sourceInsertNames(busParams(score, owner)), score)
			case field == "send.delay" || field == "send.reverb" || strings.HasPrefix(field, "send."):
				return true, ""
			default:
				return unsupported("bus " + owner + " " + field + " is not implemented")
			}
		}
		switch field {
		case "mute", "solo":
			return true, ""
		case "level":
			if owner == "music" && (sourceValue == "" || sourceValue == "-3dB" || sourceValue == "-3db" || sourceValue == "off") {
				return true, ""
			}
			if owner == "sfx" && (sourceValue == "" || sourceValue == "off") {
				return true, ""
			}
			return unsupported("bus " + owner + " level is not implemented for that value")
		case "insert":
			return mixerInsertCapability("bus", owner, sourceInsertNames(busParams(score, owner)), score)
		case "pan":
			return unsupported("bus " + owner + " pan is not implemented")
		case "out":
			return unsupported("bus " + owner + " output routing is not implemented")
		case "send.delay", "send.reverb":
			return unsupported("sends from bus " + owner + " are not implemented")
		default:
			return unsupported("bus setting " + field + " is not implemented")
		}
	case "master":
		switch field {
		case "level", "mute", "solo":
			return true, ""
		case "insert":
			if sourceValue == "" || sourceValue == "none" {
				return true, ""
			}
			return unsupported("master inserts are not implemented")
		case "pan":
			return unsupported("master pan is not implemented")
		case "out", "send.delay", "send.reverb":
			return unsupported("master sends and output routing are not implemented")
		}
	}
	return unsupported(kind + " " + field + " is not implemented")
}

func mixerInsertCapability(kind, owner string, names []string, score *notation.Score) (bool, string) {
	unsupported := func(reason string) (bool, string) { return false, "CICADA-UNSUPPORTED: " + reason }
	isGroupBus := kind == "bus" && owner != "music" && owner != "sfx"
	if (kind == "track" || isGroupBus) && len(names) > 8 {
		return unsupported(kind + " insert chain exceeds eight stages")
	}
	if kind != "track" && !isGroupBus && len(names) > 1 {
		return unsupported(kind + " insert chain is not implemented")
	}
	for _, name := range names {
		effect := findNotationEffect(score, name)
		if effect == nil {
			return unsupported("insert references undeclared effect " + name)
		}
		if (kind == "track" || isGroupBus) && effect.Kind != "drive" && effect.Kind != "eq" && effect.Kind != "comp" && effect.Kind != "deesser" && effect.Kind != "ampcab" && effect.Kind != "chorus" && effect.Kind != "transient" && effect.Kind != "width" && effect.Kind != "delay" && effect.Kind != "tape" && effect.Kind != "reverb" && effect.Kind != "multiband" && effect.Kind != "phaser" && effect.Kind != "gate" && effect.Kind != "bitcrush" && effect.Kind != "clipper" {
			return unsupported(effect.Kind + " as a " + kind + " insert is not implemented")
		}
		if kind == "bus" && !isGroupBus && (owner != "music" || effect.Kind != "comp") {
			return unsupported("music bus insert must be a compressor")
		}
		if kind == "master" {
			return unsupported("master inserts are not implemented")
		}
	}
	return true, ""
}

func mixerSendCapability(track notation.Track, target, kind string, score *notation.Score) (bool, string) {
	return mixerSendCapabilityParams(track.Params, target, kind, score)
}

func mixerSendCapabilityParams(params []notation.Param, target, kind string, score *notation.Score) (bool, string) {
	if kind != "delay" && kind != "tape" && kind != "reverb" {
		return false, "CICADA-UNSUPPORTED: send target must be a delay, tape or reverb return"
	}
	for _, param := range params {
		if param.Name != "send" || param.Target == target {
			continue
		}
		// One send per return slot. A score has one delay or tape return (slot A), and
		// each reverb is a return of its own (slot B, then C to H), so sends to
		// two different reverbs do not collide.
		other := findNotationEffect(score, param.Target)
		if other != nil && kind != "reverb" && (other.Kind == "delay" || other.Kind == "tape") {
			return false, "CICADA-UNSUPPORTED: one send per effect kind is implemented"
		}
	}
	return true, ""
}

func studioWriteAuxiliaryFile(file studioAuxiliaryFile) error {
	target, err := filetarget.Write(file.Path)
	if err != nil {
		return err
	}
	path := target.Physical
	current, err := os.ReadFile(path)
	if os.IsNotExist(err) && file.Before == nil {
		current, err = nil, nil
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(current, file.Before) || (current == nil) != (file.Before == nil) {
		return fmt.Errorf("%s changed during source edit", filepath.Base(file.Path))
	}
	// History distinguishes a file created by this edit from a preexisting
	// empty file. Undo must restore absence so Redo can safely create it.
	if file.After == nil {
		if file.Before == nil {
			return nil
		}
		// Undo of a newly created file must restore absence. Keep the displaced
		// inode so an editor writing through an open handle remains detectable.
		dir, err := studioRecoveryDir(path)
		if err != nil {
			return err
		}
		stage, err := os.CreateTemp(dir, studioRecoveryPattern(path))
		if err != nil {
			return err
		}
		stagePath := stage.Name()
		if err := stage.Close(); err != nil {
			_ = os.Remove(stagePath)
			return err
		}
		// Record the expected revision before moving the file. A failure to
		// write the recovery receipt must leave the project untouched.
		if err := studioKeepRecovery(stagePath, studioRevision(file.Before)); err != nil {
			_ = os.Remove(stagePath)
			return err
		}
		if err := os.Rename(path, stagePath); err != nil {
			_ = os.Remove(stagePath)
			_ = os.Remove(stagePath + ".revision")
			return err
		}
		displaced, err := os.ReadFile(stagePath)
		if err != nil || !bytes.Equal(displaced, file.Before) {
			// Restore only if nobody has created another file at the path.
			// A failed restoration leaves both versions available for recovery.
			if restoreErr := os.Link(stagePath, path); restoreErr != nil {
				return fmt.Errorf("%s changed during source edit; displaced file retained at %s: %w", filepath.Base(file.Path), stagePath, restoreErr)
			}
			_ = os.Remove(stagePath)
			_ = os.Remove(stagePath + ".revision")
			return fmt.Errorf("%s changed during source edit", filepath.Base(file.Path))
		}
		studioPruneRecovery(dir, path)
		return nil
	}
	if file.Before != nil {
		committed, _, err := studioWriteIfRevision(path, file.After, file.Mode, studioRevision(file.Before), nil)
		if err != nil {
			return err
		}
		if !committed {
			return fmt.Errorf("auxiliary source changed during commit")
		}
		return nil
	}
	dir, err := studioRecoveryDir(path)
	if err != nil {
		return err
	}
	stage, err := os.CreateTemp(dir, ".cicada-studio-manifest-*")
	if err != nil {
		return err
	}
	stagePath := stage.Name()
	defer os.Remove(stagePath)
	if err := stage.Chmod(file.Mode); err != nil {
		stage.Close()
		return err
	}
	if _, err := stage.Write(file.After); err != nil {
		stage.Close()
		return err
	}
	if err := stage.Sync(); err != nil {
		stage.Close()
		return err
	}
	if err := stage.Close(); err != nil {
		return err
	}
	latest, err := os.ReadFile(path)
	if os.IsNotExist(err) && file.Before == nil {
		latest, err = nil, nil
	}
	if err != nil || latest != nil {
		return fmt.Errorf("%s changed during source edit", filepath.Base(file.Path))
	}
	// Publish without replacing a file created since the absence check.
	if err := os.Link(stagePath, path); err != nil {
		return fmt.Errorf("%s changed during source edit: %w", filepath.Base(file.Path), err)
	}
	return nil
}

func studioWriteAuxiliaryFiles(files []studioAuxiliaryFile, afterWrite ...func()) error {
	for i, file := range files {
		if err := studioWriteAuxiliaryFile(file); err != nil {
			err = fmt.Errorf("%s: %w", jsonPath(file.Path), err)
			// Roll back every file already written and name each failure:
			// a discarded rollback error would leave a half-written
			// project looking like a clean refusal.
			var rollbackFailures []string
			for j := i - 1; j >= 0; j-- {
				previous := files[j]
				previous.Before, previous.After = previous.After, previous.Before
				if rollbackErr := studioWriteAuxiliaryFile(previous); rollbackErr != nil {
					rollbackFailures = append(rollbackFailures, fmt.Sprintf("%s: %v", jsonPath(previous.Path), rollbackErr))
				}
			}
			if len(rollbackFailures) > 0 {
				err = fmt.Errorf("%w; auxiliary rollback failed for %s", err, strings.Join(rollbackFailures, "; "))
			}
			return err
		}
		for _, checkpoint := range afterWrite {
			checkpoint()
		}
	}
	return nil
}

func groupBusOutChoices(owner string, buses []notation.Bus) []string {
	outOf := make(map[string]string, len(buses))
	for _, bus := range buses {
		if bus.Name == "music" || bus.Name == "sfx" {
			continue
		}
		for _, param := range bus.Params {
			if param.Name == "out" {
				outOf[bus.Name] = param.Value
			}
		}
	}
	reachesOwner := func(candidate string) bool {
		cur := candidate
		for steps := 0; steps <= len(buses); steps++ {
			if cur == owner {
				return true
			}
			next, ok := outOf[cur]
			if !ok || next == "music" || next == "master" {
				return false
			}
			cur = next
		}
		return true
	}
	choices := []string{"master", "music"}
	for _, bus := range buses {
		if bus.Name == "music" || bus.Name == "sfx" || bus.Name == owner {
			continue
		}
		if !reachesOwner(bus.Name) {
			choices = append(choices, bus.Name)
		}
	}
	return choices
}

// The mixer writer lives in the edit package; these names keep the view code
// and the other routes readable.
var (
	trackMixerSourceText  = edits.TrackMixerSourceText
	trackParams           = edits.TrackParams
	busParams             = edits.BusParams
	findNotationEffect    = edits.FindNotationEffect
	sourceRangeAt         = edits.SourceRangeAt
	validMixerIdentifier  = edits.ValidMixerIdentifier
	canonicalMixerLiteral = edits.CanonicalMixerLiteral
)
