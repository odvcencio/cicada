//go:build js && wasm

package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

const visualMaxBytes = 64 * 1024 * 1024

type visualGraphSample struct {
	Note         *int    `json:"note"`
	Velocity     *int    `json:"velocity"`
	RecipeSHA256 *string `json:"recipe_sha256"`
}

type visualAsset struct {
	ID           string             `json:"id"`
	Path         string             `json:"path"`
	SHA256       string             `json:"sha256"`
	Bytes        int64              `json:"bytes"`
	WAVSHA256    string             `json:"wav_sha256,omitempty"`
	WAVBytes     int64              `json:"wav_bytes,omitempty"`
	Encoding     string             `json:"encoding,omitempty"`
	PCMHash      string             `json:"pcm_sha256,omitempty"`
	Scale        float32            `json:"scale,omitempty"`
	Frames       int                `json:"frames"`
	Rate         int                `json:"rate"`
	Channels     int                `json:"channels"`
	SourceURL    string             `json:"source_url"`
	SourceSHA256 string             `json:"source_sha256"`
	License      string             `json:"license"`
	LicenseURL   string             `json:"license_url"`
	Attribution  string             `json:"attribution,omitempty"`
	Generated    *visualGraphSample `json:"generated,omitempty"`
}

type visualGraphBounds struct {
	KeyLow, KeyHigh, VelocityLow, VelocityHigh int
}

type visualZone struct {
	ChokeGroup                                int
	OneShot                                   bool
	ChokeSustain                              bool   `json:",omitempty"`
	Asset                                     string `json:"asset"`
	Root, KeyLow, KeyHigh                     int
	VelocityLow, VelocityHigh, Layer          int
	Group, Position, Count                    int
	Release                                   bool
	Gain, TuneCents                           float64
	Start, End, LoopStart, LoopEnd, Crossfade int
	Loop                                      bool
	GraphBounds                               *visualGraphBounds `json:"graph_bounds,omitempty"`
}

type visualGraphExtension struct {
	KeyLow     int   `json:"key_low"`
	KeyHigh    int   `json:"key_high"`
	Roots      []int `json:"roots,omitempty"`
	Velocities []int `json:"velocities,omitempty"`
}

type visualGraphRecipe struct {
	Version              int                   `json:"version"`
	Declaration          string                `json:"declaration"`
	KeyLow               int                   `json:"key_low"`
	KeyHigh              int                   `json:"key_high"`
	KeyStep              int                   `json:"key_step"`
	Velocities           []int                 `json:"velocities"`
	HoldMS               int                   `json:"hold_ms"`
	ReleaseMS            int                   `json:"release_ms"`
	Extension            *visualGraphExtension `json:"extension,omitempty"`
	PreviousDeclarations map[string]string     `json:"previous_declarations,omitempty"`
}

type visualMap struct {
	Format      string             `json:"format"`
	ID          string             `json:"id"`
	Description string             `json:"description"`
	Config      json.RawMessage    `json:"config"`
	Assets      []visualAsset      `json:"assets"`
	Zones       []visualZone       `json:"zones"`
	Recipe      *visualGraphRecipe `json:"graph_recipe,omitempty"`
}

type visualGraphRenderBackup struct {
	priorMap  *visualMap
	source    string
	candidate string
	changed   map[string]bool
	added     map[string]bool
}

type visualExpansionPlan struct {
	Recordings int   `json:"recordings"`
	Kept       int   `json:"kept"`
	LockedKeys []int `json:"locked_keys"`
	Skipped    []struct {
		Velocity int `json:"velocity"`
		Keys     int `json:"keys"`
	} `json:"skipped_layers"`
	Splits []struct {
		Keys   [2]int `json:"keys"`
		Before [2]int `json:"before"`
		After  [2]int `json:"after"`
	} `json:"splits"`
	Added []visualZone `json:"added"`
}

type visualExpansionReview struct {
	source   string
	settings string
	plan     visualExpansionPlan
}

type visualMicTake struct {
	recorder js.Value
	stream   js.Value
	timerID  js.Value
	chunks   []js.Value
	funcs    []js.Func
}

type visualZoneDrag struct {
	box       js.Value
	pointerID int
	key       string
	index     int
	zone      visualZone
}

type visualSamplerUI struct {
	ctx    context.Context
	cancel context.CancelFunc
	eb     eventBinder

	form            js.Value
	source          js.Value
	csrf            string
	mapPanel        js.Value
	codePanel       js.Value
	wavePanel       js.Value
	graphPanel      js.Value
	declaration     js.Value
	recipeSummary   js.Value
	graphStatus     js.Value
	expansionInputs js.Value
	expansionPrev   js.Value
	scroll          js.Value
	grid            js.Value
	keys            js.Value
	issue           js.Value
	micStatus       js.Value
	player          js.Value
	mapPreview      js.Value
	wavePreview     js.Value
	files           js.Value
	saveBtn         js.Value
	inspector       js.Value

	waveform        *visualWaveform
	graphRecordings *visualGraphRecordings
	resizeCb        js.Func
	scrollObserver  js.Value

	docMap          *visualMap
	selected        int
	sample          string
	problem         string
	view            string
	mapReadable     bool
	auditionCancel  context.CancelFunc
	auditionSeq     uint64
	previewURL      string
	mic             *visualMicTake
	soundpackCancel context.CancelFunc
	soundpackSeq    uint64
	graphCancel     context.CancelFunc
	graphSeq        uint64
	pendingMic      bool
	uploading       bool
	slicing         bool
	closing         bool
	previousRender  *visualGraphRenderBackup
	expansionRev    *visualExpansionReview
	expansionRange  *[2]int
	savedGraph      string
	drag            *visualZoneDrag
	wavBytes        map[string][]byte
	sliceCancel     context.CancelFunc
	sliceSeq        uint64
}

var visualNumberFields = [5]string{"Root", "KeyLow", "KeyHigh", "VelocityLow", "VelocityHigh"}
var visualEdgeLabels = [4][2]string{
	{"KeyLow", "Start key"},
	{"KeyHigh", "End key"},
	{"VelocityLow", "Quiet edge"},
	{"VelocityHigh", "Loud edge"},
}

func mountVisualSampler(host enginewasm.Context) (enginewasm.Handle, error) {
	form := resolveMountTarget(host, "#visual-sampler-form")
	if !workspacePresent(form) {
		return enginewasm.HandleFunc(func() {}), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	elems := form.Get("elements")
	graphPanel := form.Call("querySelector", "[data-visual-graph]")
	u := &visualSamplerUI{
		ctx:             ctx,
		cancel:          cancel,
		form:            form,
		source:          elems.Get("source"),
		csrf:            workspaceString(elems.Get("csrf_token"), "value"),
		mapPanel:        form.Call("querySelector", "[data-visual-map]"),
		codePanel:       form.Call("querySelector", "[data-visual-code]"),
		wavePanel:       form.Call("querySelector", "[data-visual-waveform]"),
		graphPanel:      graphPanel,
		declaration:     graphPanel.Call("querySelector", "[data-visual-declaration]"),
		recipeSummary:   graphPanel.Call("querySelector", "[data-visual-recipe]"),
		graphStatus:     graphPanel.Call("querySelector", "[data-visual-graph-status]"),
		expansionInputs: graphPanel.Call("querySelector", "[data-graph-expansion-inputs]"),
		expansionPrev:   graphPanel.Call("querySelector", "[data-graph-expansion-preview]"),
		scroll:          form.Call("querySelector", ".visual-scroll"),
		grid:            form.Call("querySelector", "[data-visual-grid]"),
		keys:            form.Call("querySelector", "[data-visual-keys]"),
		issue:           form.Call("querySelector", "[data-visual-issue]"),
		micStatus:       form.Call("querySelector", "[data-visual-capture]"),
		player:          form.Call("querySelector", "[data-visual-preview]"),
		mapPreview:      form.Call("querySelector", "[data-map-preview]"),
		wavePreview:     form.Call("querySelector", "[data-wave-preview]"),
		files:           form.Call("querySelector", "[data-visual-files]"),
		saveBtn:         form.Call("querySelector", `footer button[type="submit"]`),
		inspector:       form.Call("querySelector", "[data-visual-inspector]"),
		selected:        -1,
		view:            workspaceString(elems.Get("view"), "value"),
	}
	u.field("note").Set("value", "60")
	u.field("velocity").Set("value", "80")
	u.field("slice_sensitivity").Set("value", "50")
	u.field("slice_min_ms").Set("value", "80")
	u.field("slice_start_key").Set("value", "24")
	u.wavBytes = map[string][]byte{}
	u.waveform = newVisualWaveform(u.wavePanel, u)
	u.graphRecordings = newVisualGraphRecordings(graphPanel.Call("querySelector", "[data-graph-recordings]"), func() {
		u.syncSave(nil)
	})

	doc := js.Global().Get("document")
	for note := 0; note < 128; note++ {
		key := doc.Call("createElement", "button")
		key.Set("type", "button")
		key.Set("tabIndex", -1)
		key.Get("dataset").Set("note", strconv.Itoa(note))
		name := pitchName(note)
		key.Call("setAttribute", "aria-label", "Play "+name)
		key.Call("toggleAttribute", "data-sharp", strings.Contains(name, "♯"))
		if note%12 == 0 {
			key.Set("textContent", name)
		}
		u.keys.Call("append", key)
	}

	u.bind()
	u.read()
	initialRoot := 60
	if u.docMap != nil && u.selected >= 0 && u.selected < len(u.docMap.Zones) {
		initialRoot = u.docMap.Zones[u.selected].Root
	}
	u.field("note").Set("value", initialRoot)
	centerNote := initialRoot
	if u.docMap != nil && u.docMap.Recipe != nil {
		if u.docMap.Recipe.Extension != nil {
			centerNote = int(math.Round(float64(u.docMap.Recipe.Extension.KeyLow+u.docMap.Recipe.Extension.KeyHigh) / 2.0))
		} else {
			centerNote = int(math.Round(float64(u.docMap.Recipe.KeyLow+u.docMap.Recipe.KeyHigh) / 2.0))
		}
	}
	u.center(centerNote)
	return enginewasm.HandleFunc(u.dispose), nil
}

func (u *visualSamplerUI) dispose() {
	u.closing = true
	u.cancel()
	if u.auditionCancel != nil {
		u.auditionCancel()
	}
	if u.soundpackCancel != nil {
		u.soundpackCancel()
	}
	if u.graphCancel != nil {
		u.graphCancel()
	}
	if u.sliceCancel != nil {
		u.sliceCancel()
	}
	u.wavBytes = nil
	u.waveform.release()
	u.graphRecordings.release()
	if workspacePresent(u.scrollObserver) {
		u.scrollObserver.Call("disconnect")
	}
	u.resizeCb.Release()
	u.stopPreview()
	u.releaseMic()
	u.eb.releaseAll()
}

func (u *visualSamplerUI) field(name string) js.Value {
	return u.form.Call("querySelector", `[data-visual-field="`+name+`"]`)
}

func (u *visualSamplerUI) action(name string) js.Value {
	return u.form.Call("querySelector", `[data-visual-action="`+name+`"]`)
}

func (u *visualSamplerUI) expansionField(name string) js.Value {
	return u.expansionInputs.Call("querySelector", `[data-graph-expansion-field="`+name+`"]`)
}

func (u *visualSamplerUI) assetName(id string) string {
	if u.docMap != nil {
		for _, a := range u.docMap.Assets {
			if a.ID == id && a.Generated != nil && a.Generated.Note != nil && *a.Generated.Note >= 0 && *a.Generated.Note <= 127 && a.Generated.Velocity != nil {
				return fmt.Sprintf("%s · v%d", pitchName(*a.Generated.Note), *a.Generated.Velocity)
			}
		}
	}
	base, _, _ := strings.Cut(id, "__")
	return strings.ReplaceAll(base, "_", " ")
}

func (u *visualSamplerUI) notice(msg string, isErr bool) {
	setStatusNode(u.issue, msg, isErr)
}

func (u *visualSamplerUI) graphNotice(msg string, isErr bool) {
	setStatusNode(u.graphStatus, msg, isErr)
}

func validInstrumentID(id string) bool {
	if len(id) == 0 || len(id) > 48 || id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func validateVisualMap(m *visualMap) error {
	if m == nil || m.Format != "cicada.instrument-pack/1" || m.Assets == nil || m.Zones == nil || len(m.Config) == 0 || string(m.Config) == "null" {
		return errors.New("Use an instrument-pack document with config, assets and zones.")
	}
	for i, z := range m.Zones {
		if z.Root < 0 || z.Root > 127 || z.KeyLow < 0 || z.KeyLow > 127 || z.KeyHigh < 0 || z.KeyHigh > 127 ||
			z.VelocityLow < 1 || z.VelocityLow > 127 || z.VelocityHigh < 1 || z.VelocityHigh > 127 ||
			z.KeyLow > z.KeyHigh || z.VelocityLow > z.VelocityHigh {
			return fmt.Errorf("Zone %d needs a valid root, key span and velocity range.", i+1)
		}
		var asset *visualAsset
		for j := range m.Assets {
			if m.Assets[j].ID == z.Asset {
				asset = &m.Assets[j]
				break
			}
		}
		if asset == nil || asset.Frames < 1 || asset.Frames > 8*1024*1024 || asset.Rate < 8000 || asset.Rate > 192000 {
			return fmt.Errorf("Choose a sample for zone %d.", i+1)
		}
		start, end := z.Start, z.End
		if end == 0 {
			end = asset.Frames
		}
		if start < 0 || start > asset.Frames-1 || end < start+1 || end > asset.Frames {
			return fmt.Errorf("Zone %d needs trim points inside the recording.", i+1)
		}
		if z.Loop && (z.LoopStart < start || z.LoopStart > end-1 || z.LoopEnd < z.LoopStart+1 || z.LoopEnd > end) {
			return fmt.Errorf("Zone %d needs a loop inside its trim points.", i+1)
		}
		maxXfade := 0
		if z.Loop {
			maxXfade = (z.LoopEnd - z.LoopStart) / 2
		}
		if z.Crossfade < 0 || z.Crossfade > maxXfade {
			return fmt.Errorf("Zone %d needs a crossfade no longer than half the loop.", i+1)
		}
	}
	return nil
}

func (u *visualSamplerUI) collisions() map[int]bool {
	clashes := map[int]bool{}
	if u.docMap == nil {
		return clashes
	}
	for i, a := range u.docMap.Zones {
		for j := 0; j < i; j++ {
			b := u.docMap.Zones[j]
			if a.Release != b.Release || a.KeyLow > b.KeyHigh || b.KeyLow > a.KeyHigh ||
				a.VelocityLow > b.VelocityHigh || b.VelocityLow > a.VelocityHigh {
				continue
			}
			if a.Count > 1 && a.Count == b.Count && a.Group == b.Group && a.Layer == b.Layer && a.Position != b.Position &&
				a.KeyLow == b.KeyLow && a.KeyHigh == b.KeyHigh && a.VelocityLow == b.VelocityLow && a.VelocityHigh == b.VelocityHigh {
				continue
			}
			clashes[j] = true
			clashes[i] = true
		}
	}
	return clashes
}

func (u *visualSamplerUI) read() {
	u.mapReadable = false
	var next visualMap
	err := json.Unmarshal([]byte(u.source.Get("value").String()), &next)
	if err == nil {
		err = validateVisualMap(&next)
	}
	if err != nil {
		var synErr *json.SyntaxError
		if errors.As(err, &synErr) {
			u.problem = "Map JSON: " + err.Error()
		} else {
			u.problem = err.Error()
		}
		if u.docMap == nil {
			u.view = "code"
		}
	} else {
		u.docMap = &next
		u.mapReadable = true
		u.problem = ""
		if !validInstrumentID(next.ID) {
			u.problem = "Use a lowercase instrument name with letters, digits or underscores."
		}
	}
	u.refresh()
}

func (u *visualSamplerUI) write() {
	data, _ := json.MarshalIndent(u.docMap, "", "  ")
	u.source.Set("value", string(data)+"\n")
	u.read()
}

func (u *visualSamplerUI) tab(next string) {
	if next != u.view {
		u.stopPreview()
	}
	u.view = next
	u.form.Get("elements").Get("view").Set("value", u.view)
	u.action("show-map").Call("setAttribute", "aria-pressed", strconv.FormatBool(u.view == "map"))
	u.action("show-wave").Call("setAttribute", "aria-pressed", strconv.FormatBool(u.view == "waveform"))
	u.action("show-code").Call("setAttribute", "aria-pressed", strconv.FormatBool(u.view == "code"))
	u.action("show-graph").Call("setAttribute", "aria-pressed", strconv.FormatBool(u.view == "graph"))
	u.mapPanel.Set("hidden", u.view != "map")
	u.codePanel.Set("hidden", u.view != "code")
	u.wavePanel.Set("hidden", u.view != "waveform")
	u.graphPanel.Set("hidden", u.view != "graph")
	slot := u.mapPreview
	if u.view == "waveform" {
		slot = u.wavePreview
	}
	if !u.player.Get("parentElement").Equal(slot) {
		slot.Call("append", u.player)
	}
	if u.view != "waveform" {
		u.waveform.hide()
	}
}

func (u *visualSamplerUI) zoneRows() [][2]string {
	if u.docMap == nil {
		return nil
	}
	rows := make([][2]string, 0, len(u.docMap.Zones))
	for i, z := range u.docMap.Zones {
		rows = append(rows, [2]string{
			strconv.Itoa(i),
			fmt.Sprintf("%d. %s · %s–%s / %d–%d", i+1, u.assetName(z.Asset), pitchName(z.KeyLow), pitchName(z.KeyHigh), z.VelocityLow, z.VelocityHigh),
		})
	}
	return rows
}

func (u *visualSamplerUI) refresh() {
	targetView := "map"
	if u.view == "code" || u.view == "waveform" || (u.view == "graph" && u.docMap != nil && u.docMap.Recipe != nil) {
		targetView = u.view
	}
	u.tab(targetView)
	u.source.Set("readOnly", u.uploading)
	u.field("name").Set("disabled", !u.mapReadable || u.uploading)
	if u.docMap == nil {
		u.syncSave(map[int]bool{})
		u.notice(u.problem, true)
		return
	}
	if u.selected >= len(u.docMap.Zones) || u.selected < 0 {
		if len(u.docMap.Zones) > 0 {
			u.selected = 0
		} else {
			u.selected = -1
		}
	}
	hasSample := false
	for _, a := range u.docMap.Assets {
		if a.ID == u.sample {
			hasSample = true
			break
		}
	}
	if !hasSample {
		u.sample = ""
		if len(u.docMap.Assets) > 0 {
			u.sample = u.docMap.Assets[0].ID
		}
	}
	clash := u.collisions()
	u.syncSave(clash)
	u.field("name").Set("value", u.docMap.ID)
	sampleRows := make([][2]string, 0, len(u.docMap.Assets))
	for _, a := range u.docMap.Assets {
		lbl := u.assetName(a.ID)
		if a.Generated != nil {
			lbl += " · Rendered"
		}
		sampleRows = append(sampleRows, [2]string{a.ID, lbl})
	}
	setSelectOptions(u.field("sample"), sampleRows, u.sample, "No samples yet")
	rows := u.zoneRows()
	setSelectOptions(u.field("zone"), rows, strconv.Itoa(u.selected), "No zones yet")
	var zone *visualZone
	if u.selected >= 0 && u.selected < len(u.docMap.Zones) {
		zone = &u.docMap.Zones[u.selected]
	}
	u.inspector.Set("disabled", zone == nil || u.problem != "")
	for _, k := range visualNumberFields {
		if zone == nil {
			u.field(k).Set("value", "")
		} else {
			u.field(k).Set("value", visualZoneNum(*zone, k))
		}
	}
	u.field("OneShot").Set("checked", zone != nil && zone.OneShot)
	u.action("map").Set("disabled", u.sample == "" || u.problem != "")
	u.action("layer").Set("disabled", u.sample == "" || zone == nil || u.problem != "" || zone.Count > 1 || zone.Release || zone.VelocityLow == zone.VelocityHigh)
	u.action("auto-slice").Set("disabled", u.sample == "" || u.problem != "" || u.uploading || u.slicing)
	u.renderZones(clash)
	if u.view == "waveform" {
		u.waveform.show(u.docMap, u.selected, rows, u.problem)
	}
	if u.problem != "" {
		u.notice(u.problem, true)
	} else if len(clash) > 0 {
		ids := make([]int, 0, len(clash))
		for idx := range clash {
			ids = append(ids, idx+1)
		}
		sort.Ints(ids)
		parts := make([]string, len(ids))
		for i, id := range ids {
			parts[i] = strconv.Itoa(id)
		}
		u.notice("Zones "+strings.Join(parts, ", ")+" overlap. Separate their keys or velocities.", true)
	} else if zone != nil {
		u.notice(fmt.Sprintf("%s–%s · root %s · velocity %d–%d", pitchName(zone.KeyLow), pitchName(zone.KeyHigh), pitchName(zone.Root), zone.VelocityLow, zone.VelocityHigh), false)
	} else {
		u.notice("Drop a WAV or record a sound to map it.", false)
	}
}

func visualZoneNum(z visualZone, k string) int {
	switch k {
	case "Root":
		return z.Root
	case "KeyLow":
		return z.KeyLow
	case "KeyHigh":
		return z.KeyHigh
	case "VelocityLow":
		return z.VelocityLow
	default:
		return z.VelocityHigh
	}
}

func setVisualZoneNum(z *visualZone, k string, v int) {
	switch k {
	case "Root":
		z.Root = v
	case "KeyLow":
		z.KeyLow = v
	case "KeyHigh":
		z.KeyHigh = v
	case "VelocityLow":
		z.VelocityLow = v
	default:
		z.VelocityHigh = v
	}
}

func (u *visualSamplerUI) syncSave(clash map[int]bool) {
	if clash == nil {
		if u.docMap != nil {
			clash = u.collisions()
		} else {
			clash = map[int]bool{}
		}
	}
	var recipe *visualGraphRecipe
	if u.docMap != nil {
		recipe = u.docMap.Recipe
	}
	nextGraph := ""
	if recipe != nil {
		nextGraph = recipe.Declaration
	}
	if u.savedGraph != nextGraph && u.declaration.Get("value").String() == u.savedGraph {
		u.declaration.Set("value", nextGraph)
	}
	u.savedGraph = nextGraph
	dirty := recipe != nil && u.declaration.Get("value").String() != u.savedGraph
	busy := u.uploading || u.mic != nil || u.pendingMic || u.soundpackCancel != nil || u.graphCancel != nil
	valid := u.docMap != nil && len(u.docMap.Zones) > 0 && u.problem == "" && len(clash) == 0
	canSave := valid && !busy && !dirty
	u.action("soundpack").Set("disabled", !canSave)
	u.action("save-library").Set("disabled", !canSave)
	u.saveBtn.Set("disabled", !canSave || u.saveBtn.Get("hidden").Bool())
	u.action("show-graph").Set("hidden", recipe == nil)
	u.declaration.Set("readOnly", u.graphCancel != nil)
	u.action("cancel-render").Set("hidden", u.graphCancel == nil)
	var rerendered map[string]bool
	if u.previousRender != nil {
		rerendered = u.previousRender.changed
	}
	recSel, recTot, recOlder := u.graphRecordings.sync(u.docMap, busy, rerendered)
	u.action("rerender").Set("disabled", !valid || busy || recSel == 0 || !(dirty || recOlder))
	if recSel == recTot {
		u.action("rerender").Set("textContent", "Rerender audio")
	} else {
		u.action("rerender").Set("textContent", "Rerender selected")
	}
	u.action("reset-graph").Set("hidden", !dirty || u.graphCancel != nil)
	u.action("restore-render").Set("hidden", u.previousRender == nil || recipe == nil)
	expanded := u.previousRender != nil && u.previousRender.candidate != ""
	editedExpansion := expanded && u.source.Get("value").String() != u.previousRender.candidate
	restoreBtn := u.action("restore-render")
	if expanded {
		restoreBtn.Set("textContent", "Discard expansion")
	} else {
		restoreBtn.Set("textContent", "Restore prior render")
	}
	restoreBtn.Set("disabled", !valid || busy || dirty || editedExpansion)
	if editedExpansion {
		restoreBtn.Set("title", "The map has edits made after this expansion")
	} else {
		restoreBtn.Set("title", "")
	}
	u.action("play-prior").Set("hidden", u.previousRender == nil || recipe == nil)
	u.action("audition-rerender").Set("hidden", len(rerendered) == 0)
	u.action("audition-rerender").Set("disabled", !valid || busy || u.rerenderedZone() < 0)
	selectedAsset := ""
	if u.docMap != nil && u.selected >= 0 && u.selected < len(u.docMap.Zones) {
		selectedAsset = u.docMap.Zones[u.selected].Asset
	}
	u.wavePanel.Call("querySelector", "[data-wave-action=play-prior]").Set("hidden", !rerendered[selectedAsset])
	u.action("audition-expansion").Set("hidden", !expanded)
	u.action("audition-expansion").Set("disabled", !valid || busy)

	var rangeLow, rangeHigh int
	hasRange := false
	if recipe != nil {
		hasRange = true
		rangeLow, rangeHigh = recipe.KeyLow, recipe.KeyHigh
		if recipe.Extension != nil {
			rangeLow, rangeHigh = recipe.Extension.KeyLow, recipe.Extension.KeyHigh
		}
		if recipe.Velocities != nil {
			count := 0
			for _, a := range u.docMap.Assets {
				if a.Generated != nil {
					count++
				}
			}
			vels := append([]int(nil), recipe.Velocities...)
			if recipe.Extension != nil {
				vels = append(vels, recipe.Extension.Velocities...)
			}
			sort.Ints(vels)
			velStrs := make([]string, len(vels))
			for i, v := range vels {
				velStrs[i] = strconv.Itoa(v)
			}
			u.recipeSummary.Set("textContent", fmt.Sprintf("%d recordings · %s–%s · root spacing %d semitones · velocities %s · %d ms hold + %d ms release",
				count, pitchName(rangeLow), pitchName(rangeHigh), recipe.KeyStep, strings.Join(velStrs, ", "), recipe.HoldMS, recipe.ReleaseMS))
		}
	}
	u.syncExpansion(hasRange, rangeLow, rangeHigh, valid && !dirty, busy)
}

func (u *visualSamplerUI) rerenderedZone() int {
	if u.previousRender == nil || len(u.previousRender.changed) == 0 || u.docMap == nil {
		return -1
	}
	picked := map[string]bool{}
	for _, id := range u.graphRecordings.ids() {
		picked[id] = true
	}
	changed := func(z visualZone) bool {
		return u.previousRender.changed[z.Asset] && picked[z.Asset]
	}
	if u.selected >= 0 && u.selected < len(u.docMap.Zones) && changed(u.docMap.Zones[u.selected]) {
		return u.selected
	}
	for i, z := range u.docMap.Zones {
		if changed(z) {
			return i
		}
	}
	return -1
}

func (u *visualSamplerUI) expansionSettings() (low, high int, vels []int, ok bool) {
	lowInp := u.expansionField("key_low")
	highInp := u.expansionField("key_high")
	low, lowOK := valueAsInt(lowInp)
	high, highOK := valueAsInt(highInp)
	maxLow, _ := strconv.Atoi(workspaceString(lowInp, "max"))
	minHigh, _ := strconv.Atoi(workspaceString(highInp, "min"))
	if !lowOK || !highOK || low < 0 || low > maxLow || high < minHigh || high > 127 {
		return 0, 0, nil, false
	}
	text := strings.TrimSpace(u.expansionField("velocities").Get("value").String())
	if text != "" {
		parts := strings.Split(text, ",")
		if len(parts) > 8 {
			return 0, 0, nil, false
		}
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if len(p) < 1 || len(p) > 3 {
				return 0, 0, nil, false
			}
			v, err := strconv.Atoi(p)
			if err != nil || v < 1 || v > 127 {
				return 0, 0, nil, false
			}
			vels = append(vels, v)
		}
	} else {
		vels = []int{}
	}
	return low, high, vels, true
}

func (u *visualSamplerUI) syncExpansion(hasRange bool, rangeLow, rangeHigh int, valid, busy bool) {
	if hasRange && (u.expansionRange == nil || u.expansionRange[0] != rangeLow || u.expansionRange[1] != rangeHigh) {
		lowInp := u.expansionField("key_low")
		highInp := u.expansionField("key_high")
		lowInp.Set("min", 0)
		highInp.Set("max", 127)
		lowInp.Set("max", rangeLow)
		lowInp.Set("value", rangeLow)
		highInp.Set("min", rangeHigh)
		highInp.Set("value", rangeHigh)
		u.expansionRange = &[2]int{rangeLow, rangeHigh}
	}
	low, high, vels, hasSettings := u.expansionSettings()
	encodedSettings := ""
	if hasSettings {
		b, _ := json.Marshal(map[string]any{"key_low": low, "key_high": high, "velocities": vels})
		encodedSettings = string(b)
	}
	if u.expansionRev != nil && (u.source.Get("value").String() != u.expansionRev.source || encodedSettings != u.expansionRev.settings) {
		u.expansionRev = nil
	}
	disabled := !valid || busy || !hasRange
	u.expansionInputs.Set("disabled", disabled)
	u.action("plan-expansion").Set("disabled", disabled || !hasSettings)
	u.expansionPrev.Set("hidden", u.expansionRev == nil)
	u.action("render-expansion").Set("disabled", disabled || u.expansionRev == nil || u.expansionRev.plan.Recordings == 0)
}

func (u *visualSamplerUI) showExpansionPlan(plan visualExpansionPlan) {
	rng := func(low, high int) string {
		if low == high {
			return pitchName(low)
		}
		return pitchName(low) + "–" + pitchName(high)
	}
	u.graphPanel.Call("querySelector", "[data-graph-expansion-count]").Set("textContent",
		fmt.Sprintf("%d new recordings · %d existing recordings kept", plan.Recordings, plan.Kept))
	var changes []string
	if len(plan.LockedKeys) > 0 {
		names := make([]string, len(plan.LockedKeys))
		for i, k := range plan.LockedKeys {
			names[i] = pitchName(k)
		}
		changes = append(changes, "Existing maps kept on "+strings.Join(names, ", ")+".")
	}
	for _, skip := range plan.Skipped {
		unit := "keys"
		if skip.Keys == 1 {
			unit = "key"
		}
		changes = append(changes, fmt.Sprintf("v%d skips %d %s with a customized mapping or gap.", skip.Velocity, skip.Keys, unit))
	}
	for _, sp := range plan.Splits {
		changes = append(changes, fmt.Sprintf("%s · velocity %d–%d → %d–%d", rng(sp.Keys[0], sp.Keys[1]), sp.Before[0], sp.Before[1], sp.After[0], sp.After[1]))
	}
	for _, z := range plan.Added {
		changes = append(changes, fmt.Sprintf("Add %s · v%d (%d–%d)", rng(z.KeyLow, z.KeyHigh), z.Layer, z.VelocityLow, z.VelocityHigh))
	}
	doc := js.Global().Get("document")
	items := make([]any, len(changes))
	for i, c := range changes {
		items[i] = createEl(doc, "li", c)
	}
	u.graphPanel.Call("querySelector", "[data-graph-expansion-changes]").Call("replaceChildren", items...)
}

func (u *visualSamplerUI) checkedFetch(ctx context.Context, targetURL string, body any, contentType string) ([]byte, js.Value, error) {
	headers := map[string]string{"X-CSRF-Token": u.csrf}
	if contentType != "" {
		headers["Content-Type"] = contentType
	}
	resp, _, err := fetchJS(ctx, targetURL, methodPost, headers, body)
	if err != nil {
		return nil, js.Undefined(), err
	}
	if err := checkResponseOKJS(ctx, resp); err != nil {
		return nil, resp, err
	}
	data, err := readResponseBytesJS(ctx, resp)
	return data, resp, err
}

func (u *visualSamplerUI) rerenderGraph() {
	if u.action("rerender").Get("disabled").Bool() {
		return
	}
	if u.graphCancel != nil {
		u.graphCancel()
	}
	if u.sliceCancel != nil {
		u.sliceCancel()
	}
	u.wavBytes = nil
	u.graphSeq++
	seq := u.graphSeq
	reqCtx, reqCancel := context.WithCancel(u.ctx)
	u.graphCancel = reqCancel
	submitted := u.source.Get("value").String()
	decl := u.declaration.Get("value").String()
	assetIDs := u.graphRecordings.ids()
	if assetIDs == nil {
		assetIDs = []string{}
	}
	u.stopPreview()
	u.syncSave(nil)
	u.graphNotice("Rendering the selected recordings…", false)

	payload, _ := json.Marshal(map[string]any{
		"version": 1, "source": submitted, "declaration": decl, "asset_ids": assetIDs,
	})
	go func() {
		defer func() {
			if u.graphSeq == seq {
				u.graphCancel = nil
				u.syncSave(nil)
			}
		}()
		data, _, err := u.checkedFetch(reqCtx, "/__visual-sampler/rerender-graph", string(payload), "application/json")
		if reqCtx.Err() != nil {
			return
		}
		if err != nil {
			u.graphNotice(err.Error(), true)
			return
		}
		if u.source.Get("value").String() != submitted {
			u.graphNotice("The map changed during this render. Rerender to include those edits.", true)
			return
		}
		var result struct {
			Source     string `json:"source"`
			Recordings int    `json:"recordings"`
		}
		if err := json.Unmarshal(data, &result); err != nil {
			u.graphNotice(err.Error(), true)
			return
		}
		var candidate visualMap
		if err := json.Unmarshal([]byte(result.Source), &candidate); err != nil {
			u.graphNotice(err.Error(), true)
			return
		}
		if err := validateVisualMap(&candidate); err != nil {
			u.graphNotice(err.Error(), true)
			return
		}
		if result.Recordings == 0 {
			u.graphNotice("The selected recordings already use this graph.", false)
			return
		}
		var prior visualMap
		_ = json.Unmarshal([]byte(submitted), &prior)
		priorRev := map[string]string{}
		for _, a := range prior.Assets {
			if a.Generated != nil && a.Generated.RecipeSHA256 != nil {
				priorRev[a.ID] = *a.Generated.RecipeSHA256
			}
		}
		changed := map[string]bool{}
		for _, a := range candidate.Assets {
			if a.Generated != nil && (a.Generated.RecipeSHA256 == nil || *a.Generated.RecipeSHA256 != priorRev[a.ID]) {
				changed[a.ID] = true
			}
		}
		u.previousRender = &visualGraphRenderBackup{priorMap: &prior, changed: changed}
		u.source.Set("value", result.Source)
		if candidate.Recipe != nil {
			u.declaration.Set("value", candidate.Recipe.Declaration)
		}
		u.read()
		noun := "recordings"
		if result.Recordings == 1 {
			noun = "recording"
		}
		u.graphNotice(fmt.Sprintf("%d %s rerendered. Audition the changes, then save.", result.Recordings, noun), false)
	}()
}

func (u *visualSamplerUI) expandGraph(mode string) {
	btnKey := "render-expansion"
	if mode == "plan" {
		btnKey = "plan-expansion"
	}
	if u.action(btnKey).Get("disabled").Bool() {
		return
	}
	low, high, vels, ok := u.expansionSettings()
	if !ok {
		return
	}
	expansionObj := map[string]any{"key_low": low, "key_high": high, "velocities": vels}
	settingsBytes, _ := json.Marshal(expansionObj)
	settings := string(settingsBytes)
	submitted := u.source.Get("value").String()

	if u.graphCancel != nil {
		u.graphCancel()
	}
	if u.sliceCancel != nil {
		u.sliceCancel()
	}
	u.wavBytes = nil
	u.graphSeq++
	seq := u.graphSeq
	reqCtx, reqCancel := context.WithCancel(u.ctx)
	u.graphCancel = reqCancel
	if mode == "render" {
		u.stopPreview()
	}
	u.syncSave(nil)
	if mode == "plan" {
		u.graphNotice("Checking the proposed key and velocity bands…", false)
	} else {
		u.graphNotice(fmt.Sprintf("Rendering %d new recordings…", u.expansionRev.plan.Recordings), false)
	}
	payload, _ := json.Marshal(map[string]any{
		"version": 1, "action": mode, "source": submitted, "expansion": expansionObj,
	})
	go func() {
		defer func() {
			if u.graphSeq == seq {
				u.graphCancel = nil
				u.syncSave(nil)
			}
		}()
		data, _, err := u.checkedFetch(reqCtx, "/__visual-sampler/extend-graph", string(payload), "application/json")
		if reqCtx.Err() != nil {
			return
		}
		if err != nil {
			u.graphNotice(err.Error(), true)
			return
		}
		var resp struct {
			Source string              `json:"source"`
			Plan   visualExpansionPlan `json:"plan"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			u.graphNotice(err.Error(), true)
			return
		}
		cLow, cHigh, cVels, cOK := u.expansionSettings()
		curSettings := ""
		if cOK {
			b, _ := json.Marshal(map[string]any{"key_low": cLow, "key_high": cHigh, "velocities": cVels})
			curSettings = string(b)
		}
		if u.source.Get("value").String() != submitted || curSettings != settings {
			u.graphNotice("The map or expansion settings changed. Preview again to include those edits.", true)
			return
		}
		if mode == "plan" {
			u.expansionRev = &visualExpansionReview{source: submitted, settings: settings, plan: resp.Plan}
			u.showExpansionPlan(resp.Plan)
			if resp.Plan.Recordings == 0 {
				u.graphNotice("No new recordings fit these settings.", false)
			} else {
				u.graphNotice("", false)
			}
		} else if resp.Plan.Recordings > 0 {
			var cand visualMap
			if err := json.Unmarshal([]byte(resp.Source), &cand); err != nil {
				u.graphNotice(err.Error(), true)
				return
			}
			if err := validateVisualMap(&cand); err != nil {
				u.graphNotice(err.Error(), true)
				return
			}
			var prior visualMap
			_ = json.Unmarshal([]byte(submitted), &prior)
			added := map[string]bool{}
			for _, z := range resp.Plan.Added {
				added[z.Asset] = true
			}
			u.previousRender = &visualGraphRenderBackup{priorMap: &prior, source: submitted, candidate: resp.Source, added: added}
			u.source.Set("value", resp.Source)
			u.expansionRev = nil
			u.expansionField("velocities").Set("value", "")
			u.read()
			u.graphNotice(fmt.Sprintf("%d new recordings added to this draft. Audition them, then save the map or library version.", resp.Plan.Recordings), false)
		}
	}()
}

func (u *visualSamplerUI) priorGraphMap() *visualMap {
	if u.docMap == nil || u.docMap.Recipe == nil || u.previousRender == nil || u.previousRender.priorMap == nil {
		return nil
	}
	if u.previousRender.candidate != "" {
		return u.previousRender.priorMap
	}
	prevAssets := map[string]visualAsset{}
	for _, a := range u.previousRender.priorMap.Assets {
		prevAssets[a.ID] = a
	}
	assets := make([]visualAsset, len(u.docMap.Assets))
	for i, a := range u.docMap.Assets {
		if a.Generated != nil {
			prev, ok := prevAssets[a.ID]
			if !ok {
				return nil
			}
			assets[i] = prev
		} else {
			assets[i] = a
		}
	}
	copyMap := *u.docMap
	copyMap.Assets = assets
	copyMap.Recipe = u.previousRender.priorMap.Recipe
	return &copyMap
}

func placeZoneStyle(el js.Value, z visualZone) {
	style := el.Get("style")
	style.Set("left", fmt.Sprintf("%g%%", float64(z.KeyLow)/128.0*100.0))
	style.Set("width", fmt.Sprintf("%g%%", float64(z.KeyHigh-z.KeyLow+1)/128.0*100.0))
	style.Set("top", fmt.Sprintf("%g%%", float64(127-z.VelocityHigh)/127.0*100.0))
	style.Set("height", fmt.Sprintf("%g%%", float64(z.VelocityHigh-z.VelocityLow+1)/127.0*100.0))
}

func (u *visualSamplerUI) renderZones(clash map[int]bool) {
	doc := js.Global().Get("document")
	blocks := make([]any, 0, max(1, len(u.docMap.Zones)))
	for i, z := range u.docMap.Zones {
		box := doc.Call("createElement", "div")
		box.Set("className", "visual-zone")
		box.Get("dataset").Set("zone", strconv.Itoa(i))
		added := u.previousRender != nil && u.previousRender.added[z.Asset]
		changed := u.previousRender != nil && u.previousRender.changed[z.Asset]
		box.Call("toggleAttribute", "data-expanded", added)
		box.Call("toggleAttribute", "data-rerendered", changed)
		box.Call("toggleAttribute", "data-conflict", clash[i])
		box.Call("toggleAttribute", "data-selected", i == u.selected)
		placeZoneStyle(box, z)
		pick := doc.Call("createElement", "button")
		pick.Set("type", "button")
		pick.Set("className", "visual-zone-pick")
		suffix := ""
		if added {
			suffix = " · New"
		} else if changed {
			suffix = " · Rerendered"
		}
		pick.Call("append", createEl(doc, "span", u.assetName(z.Asset)+suffix))
		pick.Call("setAttribute", "aria-label", fmt.Sprintf("Select zone %d, %s, %s to %s", i+1, u.assetName(z.Asset), pitchName(z.KeyLow), pitchName(z.KeyHigh)))
		pick.Call("setAttribute", "aria-pressed", strconv.FormatBool(i == u.selected))
		box.Call("append", pick)
		if i == u.selected {
			for _, edge := range visualEdgeLabels {
				handle := doc.Call("createElement", "button")
				handle.Set("type", "button")
				handle.Set("className", "visual-edge")
				handle.Get("dataset").Set("edge", edge[0])
				handle.Call("setAttribute", "aria-label", edge[1])
				box.Call("append", handle)
			}
		}
		blocks = append(blocks, box)
	}
	if len(blocks) == 0 {
		empty := createEl(doc, "span", "Drop WAVs on the map")
		empty.Set("className", "visual-empty")
		blocks = append(blocks, empty)
	}
	u.grid.Call("replaceChildren", blocks...)
	var selZone *visualZone
	if u.selected >= 0 && u.selected < len(u.docMap.Zones) {
		selZone = &u.docMap.Zones[u.selected]
	}
	children := u.keys.Get("children")
	for i := 0; i < children.Length(); i++ {
		key := children.Index(i)
		note, _ := strconv.Atoi(key.Get("dataset").Get("note").String())
		key.Call("toggleAttribute", "data-root", selZone != nil && note == selZone.Root)
		covered := false
		for _, z := range u.docMap.Zones {
			if !z.Release && z.KeyLow <= note && z.KeyHigh >= note {
				covered = true
				break
			}
		}
		key.Call("toggleAttribute", "data-covered", covered)
	}
}

func (u *visualSamplerUI) rangeLabel() {
	width := u.grid.Get("clientWidth").Float() / 128.0
	if width <= 0 {
		return
	}
	sl := u.scroll.Get("scrollLeft").Float()
	cw := u.scroll.Get("clientWidth").Float()
	low := clampInt(int(math.Floor(sl/width)), 0, 127)
	high := clampInt(int(math.Floor((sl+cw-1)/width)), low, 127)
	u.form.Call("querySelector", "[data-visual-range]").Set("textContent", fmt.Sprintf("Velocity / %s–%s", pitchName(low), pitchName(high)))
}

func (u *visualSamplerUI) center(note int) {
	u.scroll.Set("scrollLeft", (float64(note)+0.5)/128.0*u.grid.Get("clientWidth").Float()-u.scroll.Get("clientWidth").Float()/2.0)
	u.rangeLabel()
}

func (u *visualSamplerUI) selectZone(i int, scrollToZone bool) {
	if u.docMap == nil || i < 0 || i >= len(u.docMap.Zones) {
		return
	}
	zone := u.docMap.Zones[i]
	u.selected = i
	u.field("note").Set("value", zone.Root)
	u.refresh()
	if scrollToZone {
		u.center(zone.Root)
	}
}

func (u *visualSamplerUI) editWaveZone(z visualZone) {
	if u.docMap == nil || u.selected < 0 || u.selected >= len(u.docMap.Zones) {
		return
	}
	u.docMap.Zones[u.selected] = z
	u.write()
}

func safeKeys(asset visualAsset, root int) (int, int) {
	low := int(math.Ceil(float64(root) + 12.0*math.Log2(0.125*96000.0/float64(asset.Rate))))
	high := int(math.Floor(float64(root) + 12.0*math.Log2(8.0*44100.0/float64(asset.Rate))))
	return clampInt(low, 0, 127), clampInt(high, 0, 127)
}

func (u *visualSamplerUI) makeZone(asset visualAsset, root int, wide bool, extraGroup int) (visualZone, error) {
	used := map[int]bool{}
	for _, z := range u.docMap.Zones {
		used[z.Group] = true
	}
	if extraGroup >= 0 {
		used[extraGroup] = true
	}
	group := 0
	for used[group] {
		group++
	}
	if group > 255 {
		return visualZone{}, errors.New("All 256 zone groups are in use.")
	}
	low, high := safeKeys(asset, root)
	span := 0
	if wide {
		span = 12
	}
	return visualZone{
		Asset: asset.ID, Root: root,
		KeyLow: clampInt(root-span, low, high), KeyHigh: clampInt(root+span, low, high),
		VelocityLow: 1, VelocityHigh: 127, Layer: 64, Group: group, Count: 1, Gain: 1, End: asset.Frames,
	}, nil
}

func (u *visualSamplerUI) addZone(asset visualAsset, root int, wide bool) error {
	z, err := u.makeZone(asset, root, wide, -1)
	if err != nil {
		return err
	}
	u.docMap.Zones = append(u.docMap.Zones, z)
	u.selected = len(u.docMap.Zones) - 1
	u.field("note").Set("value", root)
	u.write()
	u.center(root)
	return nil
}

func (u *visualSamplerUI) sliceZone(zone visualZone, asset visualAsset, cut, first int) error {
	transposition := clampInt(zone.Root, zone.KeyLow, zone.KeyHigh) - zone.Root
	makeSlice := func(key, start, end, extraGroup int) (visualZone, error) {
		root := key - transposition
		if root < 0 || root > 127 {
			return visualZone{}, errors.New("Choose slice keys that can play the recording at this pitch.")
		}
		z, err := u.makeZone(asset, root, false, extraGroup)
		if err != nil {
			return z, err
		}
		gain := zone.Gain
		if gain == 0 {
			gain = 1
		}
		z.KeyLow, z.KeyHigh, z.Start, z.End, z.Gain, z.TuneCents, z.OneShot = key, key, start, end, gain, zone.TuneCents, true
		return z, nil
	}
	left, err := makeSlice(first, zone.Start, cut, -1)
	if err != nil {
		return err
	}
	right, err := makeSlice(first+1, cut, zone.End, left.Group)
	if err != nil {
		return err
	}
	u.docMap.Zones = append(u.docMap.Zones, left, right)
	u.write()
	return nil
}

func (u *visualSamplerUI) autoSlice() {
	if u.docMap == nil || u.problem != "" || u.uploading || u.slicing {
		return
	}
	var asset *visualAsset
	for i := range u.docMap.Assets {
		if u.docMap.Assets[i].ID == u.sample {
			asset = &u.docMap.Assets[i]
			break
		}
	}
	if asset == nil && u.selected >= 0 && u.selected < len(u.docMap.Zones) {
		for i := range u.docMap.Assets {
			if u.docMap.Assets[i].ID == u.docMap.Zones[u.selected].Asset {
				asset = &u.docMap.Assets[i]
				break
			}
		}
	}
	if asset == nil && len(u.docMap.Assets) > 0 {
		asset = &u.docMap.Assets[0]
	}
	if asset == nil {
		u.notice("Upload or record a WAV sample before auto-slicing.", true)
		return
	}

	sens, ok := valueAsInt(u.field("slice_sensitivity"))
	if !ok {
		sens = 50
	}
	sens = clampInt(sens, 1, 100)
	minMS, ok := valueAsInt(u.field("slice_min_ms"))
	if !ok {
		minMS = 80
	}
	minMS = clampInt(minMS, 10, 2000)
	startKey, ok := valueAsInt(u.field("slice_start_key"))
	if !ok {
		startKey = 24
	}
	startKey = clampInt(startKey, 0, 127)

	if u.sliceCancel != nil {
		u.sliceCancel()
	}
	u.sliceSeq++
	seq := u.sliceSeq
	reqCtx, reqCancel := context.WithCancel(u.ctx)
	u.sliceCancel = reqCancel
	u.slicing = true
	u.refresh()
	statusEl := u.form.Call("querySelector", "[data-visual-slice-status]")
	if workspacePresent(statusEl) {
		statusEl.Set("textContent", "Detecting transients…")
	}

	reqBody := map[string]any{
		"asset":        *asset,
		"sensitivity":  sens,
		"min_slice_ms": minMS,
		"start_key":    startKey,
	}
	if raw, hasWAV := u.wavBytes[asset.SHA256]; hasWAV && len(raw) > 0 {
		reqBody["wav_base64"] = base64.StdEncoding.EncodeToString(raw)
	}
	payload, _ := json.Marshal(reqBody)
	selectedAsset := *asset

	go func() {
		defer func() {
			if u.sliceSeq == seq {
				u.slicing = false
				u.sliceCancel = nil
				u.refresh()
			}
		}()
		data, _, err := u.checkedFetch(reqCtx, "/__visual-sampler/auto-slice", string(payload), "application/json")
		if reqCtx.Err() != nil {
			return
		}
		if err != nil {
			if workspacePresent(statusEl) {
				statusEl.Set("textContent", err.Error())
			}
			u.notice(err.Error(), true)
			return
		}
		var reply struct {
			Slices []struct {
				Start int `json:"start"`
				End   int `json:"end"`
			} `json:"slices"`
		}
		if err := json.Unmarshal(data, &reply); err != nil {
			u.notice(err.Error(), true)
			return
		}
		if len(reply.Slices) == 0 {
			if workspacePresent(statusEl) {
				statusEl.Set("textContent", "No transients found (sample is silent).")
			}
			u.notice("No transients found at this sensitivity.", true)
			return
		}

		// Replace existing non-release zones for the sliced asset so chromatic slices
		// starting at startKey never collide with an initial wide full-file zone.
		kept := make([]visualZone, 0, len(u.docMap.Zones))
		occupiedKey := [128]bool{}
		usedGroup := map[int]bool{}
		for _, z := range u.docMap.Zones {
			if z.Asset == selectedAsset.ID && !z.Release {
				continue
			}
			kept = append(kept, z)
			usedGroup[z.Group] = true
			if !z.Release {
				for k := max(0, z.KeyLow); k <= min(127, z.KeyHigh); k++ {
					occupiedKey[k] = true
				}
			}
		}

		group := 0
		nextKey := startKey
		created := 0
		firstIdx := len(kept)
		lastKey := startKey
		for _, seg := range reply.Slices {
			for nextKey < 128 && occupiedKey[nextKey] {
				nextKey++
			}
			if nextKey > 127 {
				break
			}
			for group <= 255 && usedGroup[group] {
				group++
			}
			if group > 255 {
				break
			}
			usedGroup[group] = true
			occupiedKey[nextKey] = true
			kept = append(kept, visualZone{
				Asset:        selectedAsset.ID,
				Root:         nextKey,
				KeyLow:       nextKey,
				KeyHigh:      nextKey,
				VelocityLow:  1,
				VelocityHigh: 127,
				Layer:        64,
				Group:        group,
				Count:        1,
				Gain:         1,
				OneShot:      true,
				Start:        seg.Start,
				End:          seg.End,
			})
			lastKey = nextKey
			nextKey++
			created++
		}
		if created == 0 {
			u.notice("No free MIDI keys remain above the chosen start key.", true)
			return
		}
		u.docMap.Zones = kept
		u.selected = firstIdx
		u.field("note").Set("value", kept[firstIdx].Root)
		u.write()
		u.center(kept[firstIdx].Root)
		summary := fmt.Sprintf("Auto-sliced %d zones (%s–%s).", created, pitchName(kept[firstIdx].Root), pitchName(lastKey))
		if created == 1 {
			summary = fmt.Sprintf("Auto-sliced 1 zone (%s).", pitchName(kept[firstIdx].Root))
		}
		if workspacePresent(statusEl) {
			statusEl.Set("textContent", summary)
		}
		u.notice(summary, false)
	}()
}

func filenamePitch(name string) int {
	steps := map[byte]int{'c': 0, 'd': 2, 'e': 4, 'f': 5, 'g': 7, 'a': 9, 'b': 11}
	isPrevSep := func(b byte) bool { return b == '_' || b == ' ' || b == '-' || b == '\t' }
	isNextSep := func(b byte) bool { return b == '_' || b == '.' || b == ' ' || b == '-' || b == '\t' }
	for i := 0; i < len(name); i++ {
		if i > 0 && !isPrevSep(name[i-1]) {
			continue
		}
		c := name[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		step, ok := steps[c]
		if !ok {
			continue
		}
		j := i + 1
		acc := 0
		if j < len(name) && (name[j] == '#' || name[j] == 'b' || name[j] == 'B') {
			if name[j] == '#' {
				acc = 1
			} else {
				acc = -1
			}
			j++
		}
		if j >= len(name) {
			continue
		}
		neg := false
		if name[j] == '-' {
			neg = true
			j++
		}
		if j >= len(name) || name[j] < '0' || name[j] > '9' {
			continue
		}
		oct := int(name[j] - '0')
		if neg {
			oct = -oct
		}
		j++
		if j < len(name) && !isNextSep(name[j]) {
			continue
		}
		return clampInt((oct+1)*12+step+acc, 0, 127)
	}
	return 60
}

func (u *visualSamplerUI) saveSoundpack(toLibrary bool) {
	btnKey := "soundpack"
	if toLibrary {
		btnKey = "save-library"
	}
	if u.action(btnKey).Get("disabled").Bool() || u.docMap == nil {
		return
	}
	status := u.form.Call("querySelector", "[data-visual-pack-status]")
	fileName := u.docMap.ID + ".cicada-pack.zip"
	if u.soundpackCancel != nil {
		u.soundpackCancel()
	}
	u.soundpackSeq++
	seq := u.soundpackSeq
	reqCtx, reqCancel := context.WithCancel(u.ctx)
	u.soundpackCancel = reqCancel
	u.syncSave(nil)
	if toLibrary {
		status.Set("textContent", "Saving the map and recordings to your library…")
	} else {
		status.Set("textContent", "Packing the map and recordings…")
	}
	body, _ := json.Marshal(map[string]string{"source": u.source.Get("value").String()})

	go func() {
		defer func() {
			if u.soundpackSeq == seq {
				u.soundpackCancel = nil
				u.syncSave(nil)
			}
		}()
		path := "/__visual-sampler/export"
		if toLibrary {
			path = "/__soundpack-library/save"
		}
		resp, _, err := fetchJS(reqCtx, path, methodPost, map[string]string{
			"Content-Type": "application/json", "X-CSRF-Token": u.csrf,
		}, string(body))
		if err == nil {
			err = checkResponseOKJS(reqCtx, resp)
		}
		if reqCtx.Err() != nil {
			return
		}
		if err != nil {
			status.Set("textContent", err.Error())
			return
		}
		if toLibrary {
			data, err := readResponseBytesJS(reqCtx, resp)
			if reqCtx.Err() != nil {
				return
			}
			if err != nil {
				status.Set("textContent", err.Error())
				return
			}
			var saved struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(data, &saved)
			status.Set("textContent", saved.ID+" is in Sounds → Saved soundpacks.")
			return
		}
		blob, err := awaitPromiseJS(reqCtx, resp.Call("blob"))
		if reqCtx.Err() != nil {
			return
		}
		if err != nil {
			status.Set("textContent", err.Error())
			return
		}
		href := js.Global().Get("URL").Call("createObjectURL", blob).String()
		link := js.Global().Get("document").Call("createElement", "a")
		link.Set("href", href)
		link.Set("download", fileName)
		link.Call("click")
		var timerFn js.Func
		timerFn = js.FuncOf(func(js.Value, []js.Value) any {
			revokeObjectURL(href)
			timerFn.Release()
			return nil
		})
		js.Global().Call("setTimeout", timerFn, 60000)
		status.Set("textContent", "Downloaded "+fileName+". In another song, open Sounds, then Import soundpack in Sample packs.")
	}()
}

func (u *visualSamplerUI) addFiles(list []js.Value, hasDropNote bool, dropNote int) {
	if u.docMap == nil || u.problem != "" || u.uploading || len(list) == 0 {
		return
	}
	u.uploading = true
	u.refresh()
	go func() {
		defer func() {
			u.uploading = false
			u.source.Set("readOnly", false)
			u.field("name").Set("disabled", !u.mapReadable)
			u.syncSave(nil)
			u.files.Set("value", "")
			u.refresh()
		}()
		for i, file := range list {
			if u.ctx.Err() != nil {
				return
			}
			if file.Get("size").Float() > visualMaxBytes {
				u.notice("Choose a WAV up to 64 MiB.", true)
				return
			}
			name := file.Get("name").String()
			u.notice("Reading "+name+"…", false)
			data, _, err := u.checkedFetch(u.ctx, "/__visual-sampler/sample?name="+url.QueryEscape(name), file, "audio/wav")
			if u.ctx.Err() != nil {
				return
			}
			if err != nil {
				u.notice(err.Error(), true)
				return
			}
			var asset visualAsset
			if err := json.Unmarshal(data, &asset); err != nil {
				u.notice(err.Error(), true)
				return
			}
			if file.Get("size").Float() <= 16*1024*1024 {
				if ab, abErr := awaitPromiseJS(u.ctx, file.Call("arrayBuffer")); abErr == nil {
					u8 := js.Global().Get("Uint8Array").New(ab)
					raw := make([]byte, u8.Get("length").Int())
					js.CopyBytesToGo(raw, u8)
					u.wavBytes[asset.SHA256] = raw
				}
			}
			exists := false
			for _, item := range u.docMap.Assets {
				if item.ID == asset.ID {
					exists = true
					break
				}
			}
			if !exists {
				u.docMap.Assets = append(u.docMap.Assets, asset)
			}
			u.sample = asset.ID
			root := filenamePitch(name)
			if hasDropNote {
				root = dropNote
			}
			if len(u.docMap.Zones) == 0 || (i == 0 && hasDropNote) {
				if err := u.addZone(asset, root, !hasDropNote); err != nil {
					u.notice(err.Error(), true)
					return
				}
			} else {
				u.write()
			}
		}
		if len(list) > 1 || (u.selected >= 0 && u.selected < len(u.docMap.Zones) && u.docMap.Zones[u.selected].Asset != u.sample) {
			u.notice("Samples ready. Map a key or split the selected zone’s velocity range.", false)
		}
	}()
}

func (u *visualSamplerUI) stopPreview() {
	if u.auditionCancel != nil {
		u.auditionCancel()
		u.auditionCancel = nil
	}
	u.player.Call("pause")
	if u.previewURL != "" {
		u.player.Call("removeAttribute", "src")
		revokeObjectURL(u.previewURL)
		u.previewURL = ""
	}
	u.player.Set("hidden", true)
	playing := u.keys.Call("querySelectorAll", "[data-playing]")
	for i := 0; i < playing.Length(); i++ {
		playing.Index(i).Call("removeAttribute", "data-playing")
	}
}

func (u *visualSamplerUI) playPrior(note, velocity, zone int) {
	if prior := u.priorGraphMap(); prior != nil {
		u.play(note, velocity, zone, prior)
	} else {
		u.notice("Open the saved version to audition its render.", true)
	}
}

func (u *visualSamplerUI) play(note, velocity, zone int, alternate *visualMap) {
	if note < 0 || note > 127 || velocity < 1 || velocity > 127 {
		u.notice("Choose a MIDI key from 0 to 127 and a velocity from 1 to 127.", true)
		return
	}
	u.field("note").Set("value", note)
	u.field("velocity").Set("value", velocity)
	if u.problem != "" || u.docMap == nil || u.uploading || u.mic != nil || u.pendingMic {
		return
	}
	m := u.docMap
	if alternate != nil {
		m = alternate
	}
	active := 0
	if zone >= 0 {
		if zone < len(m.Zones) {
			active = 1
		}
	} else {
		for _, z := range m.Zones {
			if !z.Release && z.KeyLow <= note && z.KeyHigh >= note && z.VelocityLow <= velocity && z.VelocityHigh >= velocity {
				active++
			}
		}
	}
	u.stopPreview()
	children := u.keys.Get("children")
	for i := 0; i < children.Length(); i++ {
		k := children.Index(i)
		kNote, _ := strconv.Atoi(k.Get("dataset").Get("note").String())
		k.Call("toggleAttribute", "data-playing", kNote == note && active > 0)
	}
	if active == 0 {
		u.notice(fmt.Sprintf("No sample covers %s at velocity %d.", pitchName(note), velocity), false)
		return
	}
	if len(u.collisions()) > 0 {
		u.notice("Separate the overlapping zones before auditioning.", true)
		return
	}
	u.auditionSeq++
	seq := u.auditionSeq
	reqCtx, reqCancel := context.WithCancel(u.ctx)
	u.auditionCancel = reqCancel
	srcJSON := u.source.Get("value").String()
	if alternate != nil {
		b, _ := json.Marshal(alternate)
		srcJSON = string(b)
	}
	reqBody := map[string]any{"source": srcJSON, "note": note, "velocity": velocity}
	if zone >= 0 {
		reqBody["zone"] = zone
	}
	bodyBytes, _ := json.Marshal(reqBody)

	go func() {
		resp, _, err := fetchJS(reqCtx, "/__visual-sampler/audition", methodPost, map[string]string{
			"Content-Type": "application/json", "X-CSRF-Token": u.csrf,
		}, string(bodyBytes))
		if err == nil {
			err = checkResponseOKJS(reqCtx, resp)
		}
		var blob js.Value
		if err == nil {
			blob, err = awaitPromiseJS(reqCtx, resp.Call("blob"))
		}
		if reqCtx.Err() != nil {
			return
		}
		if err != nil {
			u.notice(err.Error(), true)
			return
		}
		u.previewURL = js.Global().Get("URL").Call("createObjectURL", blob).String()
		u.player.Set("src", u.previewURL)
		u.player.Set("hidden", false)
		var ended js.Func
		ended = js.FuncOf(func(js.Value, []js.Value) any {
			ended.Release()
			if u.auditionSeq == seq {
				u.keys.Get("children").Index(note).Call("removeAttribute", "data-playing")
			}
			return nil
		})
		u.player.Set("onended", ended)
		msg := fmt.Sprintf("%s at velocity %d", pitchName(note), velocity)
		u.notice(msg, false)
		if _, err := awaitPromiseJS(reqCtx, u.player.Call("play")); err != nil && reqCtx.Err() == nil {
			u.notice(msg+". Select Play in the preview.", false)
		}
	}()
}

func recordingFile(buffer js.Value) (js.Value, error) {
	channels := min(2, buffer.Get("numberOfChannels").Int())
	rate := buffer.Get("sampleRate").Int()
	length := buffer.Get("length").Int()
	samples := length * channels
	if samples <= 0 {
		return js.Undefined(), errors.New("No microphone audio arrived.")
	}
	totalBytes := 44 + samples*4
	if totalBytes > visualMaxBytes {
		return js.Undefined(), errors.New("The recording exceeds 64 MiB.")
	}
	chData := make([][]byte, channels)
	u8Ctor := js.Global().Get("Uint8Array")
	for c := 0; c < channels; c++ {
		f32 := buffer.Call("getChannelData", c)
		view := u8Ctor.New(f32.Get("buffer"), f32.Get("byteOffset"), f32.Get("byteLength"))
		raw := make([]byte, length*4)
		js.CopyBytesToGo(raw, view)
		chData[c] = raw
	}
	wav := make([]byte, totalBytes)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(totalBytes-8))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 3)
	binary.LittleEndian.PutUint16(wav[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(wav[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(wav[28:32], uint32(rate*channels*4))
	binary.LittleEndian.PutUint16(wav[32:34], uint16(channels*4))
	binary.LittleEndian.PutUint16(wav[34:36], 32)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(samples*4))
	off := 44
	for f := 0; f < length; f++ {
		sOff := f * 4
		for c := 0; c < channels; c++ {
			copy(wav[off:off+4], chData[c][sOff:sOff+4])
			off += 4
		}
	}
	u8 := u8Ctor.New(totalBytes)
	js.CopyBytesToJS(u8, wav)
	return js.Global().Get("File").New([]any{u8}, "Microphone.wav", map[string]any{"type": "audio/wav"}), nil
}

func (u *visualSamplerUI) releaseMic() {
	if u.mic == nil {
		return
	}
	take := u.mic
	u.mic = nil
	if workspacePresent(take.timerID) {
		js.Global().Call("clearTimeout", take.timerID)
	}
	if workspaceString(take.recorder, "state") == "recording" {
		take.recorder.Call("stop")
	}
	tracks := take.stream.Call("getTracks")
	for i := 0; i < tracks.Length(); i++ {
		tracks.Index(i).Call("stop")
	}
	for _, fn := range take.funcs {
		fn.Release()
	}
	u.action("record").Set("textContent", "Record microphone")
	u.action("record").Set("disabled", false)
	u.micStatus.Set("textContent", "")
	u.files.Set("disabled", false)
	u.syncSave(nil)
}

func (u *visualSamplerUI) stopMic() {
	if u.mic == nil || workspaceString(u.mic.recorder, "state") != "recording" {
		return
	}
	if workspacePresent(u.mic.timerID) {
		js.Global().Call("clearTimeout", u.mic.timerID)
	}
	u.action("record").Set("disabled", true)
	u.micStatus.Set("textContent", "Finishing recording…")
	u.mic.recorder.Call("stop")
}

func (u *visualSamplerUI) record() {
	if u.mic != nil {
		u.stopMic()
		return
	}
	if u.pendingMic || u.uploading || u.problem != "" {
		return
	}
	u.pendingMic = true
	u.syncSave(nil)
	u.action("record").Set("disabled", true)
	u.micStatus.Set("textContent", "Opening microphone…")

	go func() {
		var stream js.Value
		cleanup := func(msg, name string) {
			if workspacePresent(stream) {
				tracks := stream.Call("getTracks")
				for i := 0; i < tracks.Length(); i++ {
					tracks.Index(i).Call("stop")
				}
			}
			u.releaseMic()
			u.micStatus.Set("textContent", "")
			if name == "NotAllowedError" {
				u.notice("Microphone access was denied. Allow it in the browser or add a WAV.", true)
			} else {
				u.notice(msg, true)
			}
		}
		defer func() {
			u.pendingMic = false
			u.action("record").Set("disabled", false)
			u.syncSave(nil)
		}()
		u.stopPreview()
		recCtor := js.Global().Get("MediaRecorder")
		mediaDevs := js.Global().Get("navigator").Get("mediaDevices")
		if recCtor.Type() == js.TypeUndefined || !workspacePresent(mediaDevs) || mediaDevs.Get("getUserMedia").Type() != js.TypeFunction {
			cleanup("Open Studio in a browser with microphone capture, or add a WAV.", "")
			return
		}
		var err error
		stream, err = awaitPromiseJS(u.ctx, mediaDevs.Call("getUserMedia", map[string]any{
			"audio": map[string]any{"echoCancellation": false, "noiseSuppression": false, "autoGainControl": false},
			"video": false,
		}))
		if err != nil {
			errName := ""
			if strings.Contains(err.Error(), "NotAllowed") || strings.Contains(err.Error(), "Permission denied") {
				errName = "NotAllowedError"
			}
			cleanup(err.Error(), errName)
			return
		}
		if u.closing {
			cleanup("Microphone capture was cancelled.", "")
			return
		}
		pcm := "audio/webm;codecs=pcm"
		opts := map[string]any{"audioBitsPerSecond": 256000}
		if recCtor.Call("isTypeSupported", pcm).Bool() {
			opts = map[string]any{"mimeType": pcm}
		}
		recorder := recCtor.New(stream, opts)
		take := &visualMicTake{recorder: recorder, stream: stream}
		u.mic = take

		onData := js.FuncOf(func(_ js.Value, args []js.Value) any {
			if len(args) > 0 {
				d := args[0].Get("data")
				if d.Get("size").Int() > 0 {
					take.chunks = append(take.chunks, d)
				}
			}
			return nil
		})
		onErr := js.FuncOf(func(_ js.Value, args []js.Value) any {
			if u.mic == nil || !u.mic.recorder.Equal(recorder) {
				return nil
			}
			msg := "Microphone recording failed."
			if len(args) > 0 {
				if e := args[0].Get("error"); workspacePresent(e) {
					if m := workspaceString(e, "message"); m != "" {
						msg = m
					}
				}
			}
			u.releaseMic()
			u.notice(msg, true)
			return nil
		})
		onStop := js.FuncOf(func(js.Value, []js.Value) any {
			if u.mic == nil || !u.mic.recorder.Equal(recorder) || u.closing {
				return nil
			}
			chunks := append([]js.Value(nil), take.chunks...)
			mime := workspaceString(recorder, "mimeType")
			go func() {
				if len(chunks) == 0 {
					u.releaseMic()
					u.notice("No microphone audio arrived.", true)
					return
				}
				u.micStatus.Set("textContent", "Preparing recorded WAV…")
				jsChunks := make([]any, len(chunks))
				for i, c := range chunks {
					jsChunks[i] = c
				}
				blob := js.Global().Get("Blob").New(jsChunks, map[string]any{"type": mime})
				ab, err := awaitPromiseJS(u.ctx, blob.Call("arrayBuffer"))
				if err != nil {
					u.releaseMic()
					u.notice(err.Error(), true)
					return
				}
				oac := js.Global().Get("OfflineAudioContext").New(2, 1, 48000)
				decoded, err := awaitPromiseJS(u.ctx, oac.Call("decodeAudioData", ab))
				if u.closing {
					return
				}
				if err != nil {
					u.releaseMic()
					u.notice(err.Error(), true)
					return
				}
				u.releaseMic()
				file, err := recordingFile(decoded)
				if err != nil {
					u.notice(err.Error(), true)
					return
				}
				u.addFiles([]js.Value{file}, false, 0)
			}()
			return nil
		})
		onEnded := js.FuncOf(func(js.Value, []js.Value) any {
			if u.mic != nil && u.mic.recorder.Equal(recorder) {
				u.stopMic()
			}
			return nil
		})
		timerFn := js.FuncOf(func(js.Value, []js.Value) any { u.stopMic(); return nil })
		take.funcs = append(take.funcs, onData, onErr, onStop, onEnded, timerFn)
		recorder.Set("ondataavailable", onData)
		recorder.Set("onerror", onErr)
		recorder.Set("onstop", onStop)
		stream.Call("getAudioTracks").Index(0).Call("addEventListener", "ended", onEnded, map[string]any{"once": true})
		recorder.Call("start")
		take.timerID = js.Global().Call("setTimeout", timerFn, 60000)
		u.files.Set("disabled", true)
		u.action("record").Set("textContent", "Stop recording")
		u.micStatus.Set("textContent", "Recording")
	}()
}

func (u *visualSamplerUI) gridPosition(ev js.Value) (note, velocity int) {
	rect := u.grid.Call("getBoundingClientRect")
	xFrac := (ev.Get("clientX").Float() - rect.Get("left").Float()) / rect.Get("width").Float()
	yFrac := (ev.Get("clientY").Float() - rect.Get("top").Float()) / rect.Get("height").Float()
	return clampInt(int(math.Floor(128.0*xFrac)), 0, 127), clampInt(127-int(math.Floor(127.0*yFrac)), 1, 127)
}

func resizeZoneEdge(z *visualZone, key string, val int) {
	switch key {
	case "KeyLow":
		z.KeyLow = clampInt(val, 0, z.KeyHigh)
	case "KeyHigh":
		z.KeyHigh = clampInt(val, z.KeyLow, 127)
	case "VelocityLow":
		z.VelocityLow = clampInt(val, 1, z.VelocityHigh)
	case "VelocityHigh":
		z.VelocityHigh = clampInt(val, z.VelocityLow, 127)
	}
}

func findJSONKeyOffset(src, key string, start int) int {
	quoted := `"` + key + `"`
	idx := start
	for {
		pos := strings.Index(src[idx:], quoted)
		if pos < 0 {
			return -1
		}
		abs := idx + pos
		j := abs + len(quoted)
		for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r' || src[j] == '\n') {
			j++
		}
		if j < len(src) && src[j] == ':' {
			return abs
		}
		idx = abs + len(quoted)
	}
}

func (u *visualSamplerUI) applySelectedZone() {
	if u.docMap == nil || u.selected < 0 || u.selected >= len(u.docMap.Zones) {
		return
	}
	prev := u.docMap.Zones[u.selected]
	next := prev
	for _, k := range visualNumberFields {
		v, _ := valueAsInt(u.field(k))
		setVisualZoneNum(&next, k, v)
	}
	next.OneShot = u.field("OneShot").Get("checked").Bool()
	if next.OneShot {
		next.Loop, next.LoopStart, next.LoopEnd, next.Crossfade = false, 0, 0, 0
	}
	if next.VelocityLow != prev.VelocityLow || next.VelocityHigh != prev.VelocityHigh {
		next.Layer = (next.VelocityLow + next.VelocityHigh) / 2
	}
	cand := *u.docMap
	cand.Zones = append([]visualZone(nil), u.docMap.Zones...)
	cand.Zones[u.selected] = next
	if err := validateVisualMap(&cand); err != nil {
		u.notice(err.Error(), true)
		return
	}
	u.docMap = &cand
	u.write()
	u.center(next.Root)
}

func (u *visualSamplerUI) bind() {
	win := js.Global().Get("window")

	u.eb.on(u.grid, "pointerdown", func(ev js.Value) {
		handle := elClosest(ev.Get("target"), "[data-edge]")
		if !workspacePresent(handle) || ev.Get("button").Int() != 0 || u.problem != "" || u.uploading || u.mic != nil {
			return
		}
		ev.Call("preventDefault")
		box := elClosest(handle, "[data-zone]")
		idx, _ := strconv.Atoi(box.Get("dataset").Get("zone").String())
		if idx < 0 || idx >= len(u.docMap.Zones) {
			return
		}
		pid := ev.Get("pointerId").Int()
		u.drag = &visualZoneDrag{
			box: box, pointerID: pid, key: handle.Get("dataset").Get("edge").String(),
			index: idx, zone: u.docMap.Zones[idx],
		}
		u.grid.Call("setPointerCapture", pid)
	})
	u.eb.on(u.grid, "pointermove", func(ev js.Value) {
		if u.drag == nil || u.drag.pointerID != ev.Get("pointerId").Int() {
			return
		}
		note, vel := u.gridPosition(ev)
		v := vel
		if strings.HasPrefix(u.drag.key, "Key") {
			v = note
		}
		resizeZoneEdge(&u.drag.zone, u.drag.key, v)
		placeZoneStyle(u.drag.box, u.drag.zone)
	})
	u.eb.on(u.grid, "pointerup", func(ev js.Value) {
		if u.drag == nil || u.drag.pointerID != ev.Get("pointerId").Int() {
			return
		}
		z := u.drag.zone
		if strings.HasPrefix(u.drag.key, "Velocity") {
			z.Layer = (z.VelocityLow + z.VelocityHigh) / 2
		}
		u.docMap.Zones[u.drag.index] = z
		u.drag = nil
		u.write()
	})
	u.eb.on(u.grid, "pointercancel", func(js.Value) {
		u.drag = nil
		u.refresh()
	})
	u.eb.on(u.grid, "click", func(ev js.Value) {
		if workspacePresent(elClosest(ev.Get("target"), "[data-edge]")) {
			return
		}
		if zEl := elClosest(ev.Get("target"), "[data-zone]"); workspacePresent(zEl) {
			idx, _ := strconv.Atoi(zEl.Get("dataset").Get("zone").String())
			u.selectZone(idx, false)
		} else if u.docMap != nil && len(u.docMap.Zones) > 0 {
			note, vel := u.gridPosition(ev)
			u.play(note, vel, -1, nil)
		}
	})
	u.eb.on(u.keys, "click", func(ev js.Value) {
		target := ev.Get("target")
		if domHas(target, "data-note") {
			note, _ := strconv.Atoi(target.Get("dataset").Get("note").String())
			vel, _ := valueAsInt(u.field("velocity"))
			u.play(note, vel, -1, nil)
		}
	})
	u.eb.on(u.scroll, "scroll", func(js.Value) { u.rangeLabel() })
	u.resizeCb = js.FuncOf(func(js.Value, []js.Value) any {
		rootNote := 60
		if u.docMap != nil && u.selected >= 0 && u.selected < len(u.docMap.Zones) {
			rootNote = u.docMap.Zones[u.selected].Root
		}
		u.center(rootNote)
		return nil
	})
	u.scrollObserver = js.Global().Get("ResizeObserver").New(u.resizeCb)
	u.scrollObserver.Call("observe", u.scroll)

	u.eb.on(u.source, "input", func(js.Value) { u.read() })
	u.eb.on(u.declaration, "input", func(js.Value) {
		u.syncSave(nil)
		if u.declaration.Get("value").String() != u.savedGraph {
			u.graphNotice("Rerender to use these graph edits.", false)
		} else {
			u.graphNotice("", false)
		}
	})
	u.eb.on(u.expansionInputs, "input", func(js.Value) { u.syncSave(nil) })
	u.eb.on(u.files, "change", func(js.Value) {
		fl := u.files.Get("files")
		list := make([]js.Value, fl.Length())
		for i := range list {
			list[i] = fl.Index(i)
		}
		u.addFiles(list, false, 0)
	})
	u.eb.on(u.mapPanel, "dragover", func(ev js.Value) {
		types := ev.Get("dataTransfer").Get("types")
		if types.Call("includes", "Files").Bool() {
			ev.Call("preventDefault")
			u.mapPanel.Get("dataset").Set("drop", "")
		}
	})
	u.eb.on(u.mapPanel, "dragleave", func(ev js.Value) {
		if !u.mapPanel.Call("contains", ev.Get("relatedTarget")).Bool() {
			u.mapPanel.Call("removeAttribute", "data-drop")
		}
	})
	u.eb.on(u.mapPanel, "drop", func(ev js.Value) {
		fl := ev.Get("dataTransfer").Get("files")
		if fl.Length() == 0 {
			return
		}
		ev.Call("preventDefault")
		u.mapPanel.Call("removeAttribute", "data-drop")
		if u.mic != nil || u.pendingMic {
			return
		}
		target := ev.Get("target")
		hasNote, dropNote := false, 0
		if key := elClosest(target, "[data-note]"); workspacePresent(key) {
			hasNote = true
			dropNote, _ = strconv.Atoi(key.Get("dataset").Get("note").String())
		} else if u.grid.Call("contains", target).Bool() && u.docMap != nil && len(u.docMap.Zones) > 0 {
			hasNote = true
			dropNote, _ = u.gridPosition(ev)
		}
		list := make([]js.Value, fl.Length())
		for i := range list {
			list[i] = fl.Index(i)
		}
		u.addFiles(list, hasNote, dropNote)
	})
	u.eb.on(u.form, "submit", func(ev js.Value) {
		if u.saveBtn.Get("disabled").Bool() {
			ev.Call("preventDefault")
		}
	})
	u.eb.on(u.form, "keydown", func(ev js.Value) {
		if workspaceString(ev, "key") != "Enter" {
			return
		}
		target := ev.Get("target")
		if u.expansionInputs.Call("contains", target).Bool() {
			ev.Call("preventDefault")
			u.expandGraph("plan")
			return
		}
		if target.Get("dataset").Type() == js.TypeObject {
			if fk := target.Get("dataset").Get("visualField"); fk.Type() == js.TypeString {
				key := fk.String()
				for _, nf := range visualNumberFields {
					if nf == key {
						ev.Call("preventDefault")
						u.applySelectedZone()
						return
					}
				}
				if key == "note" || key == "velocity" {
					ev.Call("preventDefault")
					n, _ := valueAsInt(u.field("note"))
					v, _ := valueAsInt(u.field("velocity"))
					u.play(n, v, -1, nil)
				}
			}
		}
	})
	u.eb.on(u.form, "change", func(ev js.Value) {
		target := ev.Get("target")
		if target.Get("dataset").Type() != js.TypeObject {
			return
		}
		fk := target.Get("dataset").Get("visualField")
		if fk.Type() != js.TypeString {
			return
		}
		switch fk.String() {
		case "name":
			if !target.Get("disabled").Bool() && !target.Get("readOnly").Bool() && u.docMap != nil {
				u.docMap.ID = strings.TrimSpace(target.Get("value").String())
				u.write()
			}
		case "zone":
			idx, _ := strconv.Atoi(target.Get("value").String())
			u.selectZone(idx, true)
		case "sample":
			u.sample = target.Get("value").String()
		}
	})
	u.eb.on(u.form, "click", func(ev js.Value) {
		btn := elClosest(ev.Get("target"), "[data-visual-action]")
		if !workspacePresent(btn) {
			return
		}
		act := btn.Get("dataset").Get("visualAction").String()
		switch act {
		case "lower":
			u.scroll.Set("scrollLeft", u.scroll.Get("scrollLeft").Float()-12.0*u.grid.Get("clientWidth").Float()/128.0)
		case "higher":
			u.scroll.Set("scrollLeft", u.scroll.Get("scrollLeft").Float()+12.0*u.grid.Get("clientWidth").Float()/128.0)
		case "show-map":
			u.tab("map")
			u.read()
			if n, ok := valueAsInt(u.field("note")); ok {
				u.center(n)
			}
		case "show-wave":
			u.tab("waveform")
			u.read()
		case "show-graph":
			u.tab("graph")
			u.read()
		case "show-code":
			u.tab("code")
			u.source.Call("focus")
			if u.problem != "" || u.selected < 0 {
				return
			}
			src := u.source.Get("value").String()
			zonesAt := findJSONKeyOffset(src, "zones", 0)
			if zonesAt < 0 {
				return
			}
			at := zonesAt
			for i := 0; i <= u.selected; i++ {
				next := findJSONKeyOffset(src, "asset", at)
				if next < 0 {
					return
				}
				at = next
				if i < u.selected {
					at += len(`"asset"`)
				}
			}
			u.source.Call("setSelectionRange", at, at)
			lineHeight, _ := strconv.ParseFloat(strings.TrimSuffix(js.Global().Call("getComputedStyle", u.source).Get("lineHeight").String(), "px"), 64)
			if lineHeight > 0 {
				lines := strings.Count(src[:at], "\n")
				u.source.Set("scrollTop", float64(lines)*lineHeight)
			}
		case "rerender":
			u.rerenderGraph()
		case "audition-rerender":
			idx := u.rerenderedZone()
			if idx < 0 {
				return
			}
			u.tab("waveform")
			u.selectZone(idx, false)
			u.waveform.audition(false)
		case "plan-expansion":
			u.expandGraph("plan")
		case "render-expansion":
			u.expandGraph("render")
		case "audition-expansion":
			idx := -1
			if u.docMap != nil && u.previousRender != nil {
				for i, z := range u.docMap.Zones {
					if u.previousRender.added[z.Asset] {
						idx = i
						break
					}
				}
			}
			if idx < 0 {
				u.graphNotice("Choose an added recording from Map to audition it.", true)
				return
			}
			added := u.docMap.Zones[idx]
			note := clampInt(added.Root, added.KeyLow, added.KeyHigh)
			u.tab("map")
			u.selectZone(idx, false)
			u.center(note)
			u.play(note, added.Layer, -1, nil)
		case "cancel-render":
			if u.graphCancel != nil {
				u.graphCancel()
			}
			u.graphNotice("Render canceled. Your graph draft and map are ready to edit.", false)
		case "reset-graph":
			u.declaration.Set("value", u.savedGraph)
			u.graphNotice("", false)
			u.syncSave(nil)
		case "restore-render":
			if u.previousRender != nil && u.previousRender.candidate != "" {
				if u.source.Get("value").String() != u.previousRender.candidate {
					return
				}
				u.stopPreview()
				u.source.Set("value", u.previousRender.source)
				u.previousRender = nil
				u.read()
				u.graphNotice("Expansion discarded. Your earlier map and waveform edits are ready.", false)
				return
			}
			prior := u.priorGraphMap()
			if prior == nil {
				u.graphNotice("Open the saved version to audition its render.", true)
				return
			}
			u.stopPreview()
			u.docMap = prior
			u.previousRender = nil
			u.write()
			u.graphNotice("Prior audio restored with your current mapping and waveform edits.", false)
		case "apply":
			u.applySelectedZone()
		case "remove":
			if u.docMap == nil || u.selected < 0 || u.selected >= len(u.docMap.Zones) {
				return
			}
			u.docMap.Zones = append(u.docMap.Zones[:u.selected], u.docMap.Zones[u.selected+1:]...)
			u.write()
		case "auto-slice":
			u.autoSlice()
		case "map":
			root, ok := valueAsInt(u.field("note"))
			if !ok || root < 0 || root > 127 {
				u.notice("Choose a MIDI key from 0 to 127.", true)
				return
			}
			var asset *visualAsset
			for i := range u.docMap.Assets {
				if u.docMap.Assets[i].ID == u.sample {
					asset = &u.docMap.Assets[i]
					break
				}
			}
			if asset == nil {
				return
			}
			if err := u.addZone(*asset, root, false); err != nil {
				u.notice(err.Error(), true)
			}
		case "layer":
			if u.docMap == nil || u.selected < 0 || u.selected >= len(u.docMap.Zones) {
				return
			}
			z := &u.docMap.Zones[u.selected]
			var asset *visualAsset
			for i := range u.docMap.Assets {
				if u.docMap.Assets[i].ID == u.sample {
					asset = &u.docMap.Assets[i]
					break
				}
			}
			if asset == nil {
				return
			}
			layer, err := u.makeZone(*asset, z.Root, false, -1)
			if err != nil {
				u.notice(err.Error(), true)
				return
			}
			split := (z.VelocityLow + z.VelocityHigh) / 2
			layer.KeyLow, layer.KeyHigh, layer.OneShot = z.KeyLow, z.KeyHigh, z.OneShot
			layer.VelocityLow, layer.VelocityHigh = split+1, z.VelocityHigh
			layer.Layer = (layer.VelocityLow + layer.VelocityHigh) / 2
			z.VelocityHigh = split
			z.Layer = (z.VelocityLow + z.VelocityHigh) / 2
			u.docMap.Zones = append(u.docMap.Zones, layer)
			u.selected = len(u.docMap.Zones) - 1
			u.write()
		case "play":
			n, _ := valueAsInt(u.field("note"))
			v, _ := valueAsInt(u.field("velocity"))
			u.play(n, v, -1, nil)
		case "play-prior":
			n, _ := valueAsInt(u.field("note"))
			v, _ := valueAsInt(u.field("velocity"))
			u.playPrior(n, v, -1)
		case "soft":
			n, _ := valueAsInt(u.field("note"))
			u.play(n, 32, -1, nil)
		case "medium":
			n, _ := valueAsInt(u.field("note"))
			u.play(n, 80, -1, nil)
		case "hard":
			n, _ := valueAsInt(u.field("note"))
			u.play(n, 120, -1, nil)
		case "record":
			u.record()
		case "soundpack":
			u.saveSoundpack(false)
		case "save-library":
			u.saveSoundpack(true)
		}
	})

	u.eb.on(win, "pagehide", func(js.Value) {
		u.closing = true
		u.waveform.hide()
		if u.soundpackCancel != nil {
			u.soundpackCancel()
		}
		if u.graphCancel != nil {
			u.graphCancel()
		}
		u.stopPreview()
		u.releaseMic()
	})
	u.eb.on(win, "pageshow", func(js.Value) { u.closing = false })
}
