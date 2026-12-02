//go:build js && wasm

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

type soundpackEntry struct {
	ID          string   `json:"id"`
	SHA256      string   `json:"sha256"`
	DisplayName string   `json:"display_name"`
	Description string   `json:"description"`
	SavedAt     string   `json:"saved_at"`
	Zones       int      `json:"zones"`
	KeyLow      int      `json:"key_low"`
	KeyHigh     int      `json:"key_high"`
	Bytes       int64    `json:"bytes"`
	Favorite    bool     `json:"favorite"`
	Tags        []string `json:"tags"`
}

type soundpackCatalogResponse struct {
	Entries    []soundpackEntry `json:"entries"`
	Removed    []soundpackEntry `json:"removed"`
	Unreadable int              `json:"unreadable"`
}

type soundpackUsageTrack struct {
	ID         string `json:"id"`
	Updateable bool   `json:"updateable"`
	MixState   string `json:"mix_state"`
}

type soundpackUsageSong struct {
	Title   string                `json:"title"`
	Path    string                `json:"path"`
	Current bool                  `json:"current"`
	Tracks  []soundpackUsageTrack `json:"tracks"`
}

type soundpackUsage struct {
	SHA256      string               `json:"sha256"`
	Checked     int                  `json:"checked"`
	Unavailable int                  `json:"unavailable"`
	Error       string               `json:"error"`
	Newer       []soundpackEntry     `json:"newer"`
	Songs       []soundpackUsageSong `json:"songs"`
}

type soundpackAuditionClip struct {
	Peaks       []float32
	Duration    float64
	URL         string
	Label       string
	WithoutPart string
}

type soundpackPreviewState struct {
	audio  js.Value
	cancel context.CancelFunc
	url    string
}

type soundpackTrackPreview struct {
	audio  js.Value
	button js.Value
	cancel context.CancelFunc
	clip   *soundpackAuditionClip
}

type soundpackComparison struct {
	tracks    map[string]bool
	pin       string
	mode      string
	bar       string
	loop      bool
	refused   bool
	submitted bool
	notice    string
	clips     map[string]*soundpackAuditionClip
}

type soundpackLibraryUI struct {
	ctx        context.Context
	cancel     context.CancelFunc
	eb         eventBinder
	dateFormat js.Value

	groups        map[string][]soundpackEntry
	groupOrder    []string
	removed       []soundpackEntry
	unreadable    int
	loaded        bool
	opened        bool
	query         string
	tag           string
	favoritesOnly bool
	selected      string
	pin           string

	catalogCancel context.CancelFunc
	catalogSeq    uint64
	preview       *soundpackPreviewState

	confirming   *soundpackEntry
	managing     bool
	draftID      string
	draftName    string
	hasDraftName bool
	draftTags    string
	hasDraftTags bool
	noticeText   string
	noticeErr    bool
	hasNotice    bool

	usageEntry    *soundpackEntry
	usage         *soundpackUsage
	usageCancel   context.CancelFunc
	usageSeq      uint64
	usageOpen     bool
	archivedPin   string
	usageRevision string

	comparison    *soundpackComparison
	trackPreview  *soundpackTrackPreview
	removeUpdated func()
}

const soundpackLibrarySelector = "[data-soundpack-library]"

func mountSoundpackLibrary(_ enginewasm.Context) (enginewasm.Handle, error) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &soundpackLibraryUI{
		ctx:    ctx,
		cancel: cancel,
		groups: map[string][]soundpackEntry{},
		dateFormat: js.Global().Get("Intl").Get("DateTimeFormat").New(js.Undefined(), map[string]any{
			"month": "short", "day": "numeric", "hour": "numeric", "minute": "numeric",
		}),
	}
	s.bind()
	return enginewasm.HandleFunc(s.dispose), nil
}

func (s *soundpackLibraryUI) dispose() {
	s.cancel()
	if s.removeUpdated != nil {
		s.removeUpdated()
	}
	if s.catalogCancel != nil {
		s.catalogCancel()
	}
	if s.usageCancel != nil {
		s.usageCancel()
	}
	s.stopPreview("")
	s.resetAuditions(s.panel())
	s.eb.releaseAll()
}

func (s *soundpackLibraryUI) panel() js.Value {
	return js.Global().Get("document").Call("querySelector", soundpackLibrarySelector)
}

func soundpackField(root js.Value, key string) js.Value {
	return root.Call("querySelector", `[data-soundpack-field="`+key+`"]`)
}

func soundpackAction(root js.Value, key string) js.Value {
	return root.Call("querySelector", `[data-soundpack-action="`+key+`"]`)
}

func soundpackTitle(entry soundpackEntry) string {
	if entry.DisplayName != "" {
		return entry.DisplayName
	}
	return strings.ReplaceAll(entry.ID, "_", " ")
}

func soundpackNormalize(text string) string {
	return strings.ToLower(strings.NewReplacer("_", " ", "-", " ").Replace(text))
}

func soundpackPlural(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

func (s *soundpackLibraryUI) versionLabel(entry soundpackEntry) string {
	formatted := s.dateFormat.Call("format", js.Global().Get("Date").New(entry.SavedAt)).String()
	shortHash := entry.SHA256
	if len(shortHash) > 7 {
		shortHash = shortHash[:7]
	}
	return shortHash + " · " + formatted
}

func soundpackSummary(entry soundpackEntry) string {
	rng := ""
	if entry.KeyLow >= 0 {
		if entry.KeyLow == entry.KeyHigh {
			rng = " · " + pitchName(entry.KeyLow)
		} else {
			rng = " · " + pitchName(entry.KeyLow) + "–" + pitchName(entry.KeyHigh)
		}
	}
	var size string
	if entry.Bytes >= 1024*1024 {
		size = fmt.Sprintf("%.1f MiB", float64(entry.Bytes)/(1024*1024))
	} else {
		size = fmt.Sprintf("%d KiB", max(1, int(math.Round(float64(entry.Bytes)/1024.0))))
	}
	return fmt.Sprintf("%d %s%s · %s", entry.Zones, soundpackPlural(entry.Zones, "zone", "zones"), rng, size)
}

func (s *soundpackLibraryUI) selectedVersion() (soundpackEntry, bool) {
	revs := s.groups[s.selected]
	if len(revs) == 0 {
		return soundpackEntry{}, false
	}
	for _, entry := range revs {
		if entry.SHA256 == s.pin {
			return entry, true
		}
	}
	return revs[0], true
}

func (s *soundpackLibraryUI) stopPreview(msg string) {
	if s.preview != nil {
		if s.preview.cancel != nil {
			s.preview.cancel()
		}
		audio := s.preview.audio
		audio.Call("pause")
		audio.Call("removeAttribute", "src")
		audio.Set("hidden", true)
		revokeObjectURL(s.preview.url)
		s.preview = nil
	}
	if root := s.panel(); workspacePresent(root) {
		if btn := soundpackAction(root, "preview"); workspacePresent(btn) {
			btn.Set("textContent", "Preview")
		}
		setStatusNode(root.Call("querySelector", "[data-soundpack-preview-status]"), msg, false)
	}
}

func (s *soundpackLibraryUI) showSelection(root js.Value) {
	revs := s.groups[s.selected]
	entry, ok := s.selectedVersion()
	detail := root.Call("querySelector", ".saved-soundpack-detail")
	detail.Set("hidden", !ok)
	rows := root.Call("querySelectorAll", "[data-soundpack-id]")
	for i := 0; i < rows.Length(); i++ {
		row := rows.Index(i)
		row.Call("setAttribute", "aria-pressed", strconv.FormatBool(row.Get("dataset").Get("soundpackId").String() == s.selected))
	}
	if !ok {
		s.cancelRemoval(root)
		s.syncUsage(root)
		return
	}
	if s.pin != "" && s.pin != entry.SHA256 {
		s.stopPreview("")
	}
	s.pin = entry.SHA256
	if s.confirming != nil && s.confirming.SHA256 == s.pin {
		s.showRemoval(root)
	} else {
		s.cancelRemoval(root)
	}
	root.Call("querySelector", "[data-soundpack-name]").Set("textContent", soundpackTitle(entry))
	root.Call("querySelector", "[data-soundpack-info]").Set("textContent", soundpackSummary(entry))
	star := soundpackAction(root, "favorite")
	if entry.Favorite {
		star.Set("textContent", "★")
	} else {
		star.Set("textContent", "☆")
	}
	star.Call("setAttribute", "aria-pressed", strconv.FormatBool(entry.Favorite))

	doc := js.Global().Get("document")
	chips := make([]any, 0, len(entry.Tags))
	for _, label := range entry.Tags {
		btn := createEl(doc, "button", label)
		btn.Set("type", "button")
		lower := strings.ToLower(label)
		btn.Get("dataset").Set("soundpackTag", lower)
		btn.Call("setAttribute", "aria-label", "Filter by "+label)
		btn.Call("setAttribute", "aria-pressed", strconv.FormatBool(lower == s.tag))
		chips = append(chips, btn)
	}
	root.Call("querySelector", ".saved-soundpack-tags").Call("replaceChildren", chips...)

	verRows := make([][2]string, 0, len(revs))
	for i, item := range revs {
		prefix := ""
		if i == 0 {
			prefix = "Latest · "
		}
		verRows = append(verRows, [2]string{item.SHA256, prefix + s.versionLabel(item)})
	}
	setSelectOptions(soundpackField(root, "version"), verRows, s.pin, "")

	if s.draftID != s.selected {
		s.draftID = s.selected
		s.hasDraftName, s.hasDraftTags = false, false
	}
	nameVal := soundpackTitle(entry)
	if s.hasDraftName {
		nameVal = s.draftName
	}
	soundpackField(root, "display_name").Set("value", nameVal)
	tagsVal := strings.Join(entry.Tags, ", ")
	if s.hasDraftTags {
		tagsVal = s.draftTags
	}
	soundpackField(root, "tags").Set("value", tagsVal)

	if form := detail.Call("querySelector", ".saved-soundpack-load"); workspacePresent(form) {
		elems := form.Get("elements")
		elems.Get("soundpack_pin").Set("value", s.pin)
		elems.Get("name").Set("placeholder", entry.ID)
		form.Call("querySelector", `[type="submit"]`).Set("disabled", false)
	}
	if editForm := detail.Call("querySelector", "[data-soundpack-open-map]"); workspacePresent(editForm) {
		editForm.Get("elements").Get("edit_library_pack").Set("value", s.pin)
		editForm.Call("querySelector", `[type="submit"]`).Set("disabled", false)
	}
	s.syncUsage(root)
}

func (s *soundpackLibraryUI) render(root js.Value) {
	tags := map[string]string{}
	for _, id := range s.groupOrder {
		revs := s.groups[id]
		if len(revs) == 0 {
			continue
		}
		for _, label := range revs[0].Tags {
			tags[strings.ToLower(label)] = label
		}
	}
	if s.tag != "" {
		if _, ok := tags[s.tag]; !ok {
			s.tag = ""
		}
	}
	tagKeys := make([]string, 0, len(tags))
	for k := range tags {
		tagKeys = append(tagKeys, k)
	}
	sort.Strings(tagKeys)
	tagRows := make([][2]string, 0, len(tagKeys)+1)
	tagRows = append(tagRows, [2]string{"", "All tags"})
	for _, k := range tagKeys {
		tagRows = append(tagRows, [2]string{k, tags[k]})
	}
	tagFilter := soundpackField(root, "filter-tag")
	setSelectOptions(tagFilter, tagRows, s.tag, "")
	tagFilter.Set("disabled", len(tags) == 0)
	soundpackAction(root, "filter-favorites").Call("setAttribute", "aria-pressed", strconv.FormatBool(s.favoritesOnly))

	words := strings.Fields(soundpackNormalize(s.query))
	var matches [][]soundpackEntry
	selectedMatch := false
	for _, id := range s.groupOrder {
		revs := s.groups[id]
		if len(revs) == 0 {
			continue
		}
		entry := revs[0]
		if s.favoritesOnly && !entry.Favorite {
			continue
		}
		if s.tag != "" {
			hasTag := false
			for _, label := range entry.Tags {
				if strings.ToLower(label) == s.tag {
					hasTag = true
					break
				}
			}
			if !hasTag {
				continue
			}
		}
		if len(words) > 0 {
			var parts []string
			parts = append(parts, entry.ID, soundpackTitle(entry))
			parts = append(parts, entry.Tags...)
			for _, item := range revs {
				parts = append(parts, item.Description)
			}
			haystack := soundpackNormalize(strings.Join(parts, " "))
			ok := true
			for _, w := range words {
				if !strings.Contains(haystack, w) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		if entry.ID == s.selected {
			selectedMatch = true
		}
		matches = append(matches, revs)
	}
	if !selectedMatch {
		s.stopPreview("")
		if len(matches) > 0 {
			s.selected = matches[0][0].ID
		} else {
			s.selected = ""
		}
		s.pin = ""
	}
	doc := js.Global().Get("document")
	rows := make([]any, 0, len(matches))
	for _, revs := range matches {
		entry := revs[0]
		row := doc.Call("createElement", "li")
		btn := doc.Call("createElement", "button")
		btn.Set("type", "button")
		btn.Get("dataset").Set("soundpackId", entry.ID)
		name := createEl(doc, "strong", soundpackTitle(entry))
		if entry.Favorite {
			star := createEl(doc, "span", " ★")
			star.Call("setAttribute", "aria-label", "Favorite")
			name.Call("append", star)
		}
		detailText := soundpackSummary(entry)
		if len(revs) > 1 {
			detailText = fmt.Sprintf("%d versions · %s", len(revs), detailText)
		}
		detail := createEl(doc, "small", detailText)
		btn.Call("append", name, detail)
		row.Call("append", btn)
		rows = append(rows, row)
	}
	root.Call("querySelector", ".saved-soundpack-results").Call("replaceChildren", rows...)

	filtered := len(words) > 0 || s.tag != "" || s.favoritesOnly
	var status string
	if len(matches) > 0 {
		status = fmt.Sprintf("%d %s", len(matches), soundpackPlural(len(matches), "instrument", "instruments"))
	} else if filtered {
		status = "No saved soundpacks match."
	} else {
		status = "Use Save to library in Visual Sampler or import a soundpack."
	}
	if s.unreadable > 0 {
		status += fmt.Sprintf(" %d saved %s attention.", s.unreadable, soundpackPlural(s.unreadable, "version needs", "versions need"))
	}
	setStatusNode(root.Call("querySelector", "[data-soundpack-results]"), status, false)
	s.showSelection(root)
	s.renderRemoved(root)
	if s.hasNotice {
		setStatusNode(root.Call("querySelector", "[data-soundpack-manage-status]"), s.noticeText, s.noticeErr)
	}
	s.setManagementBusy(root)
}

func (s *soundpackLibraryUI) refresh(root js.Value, done func(bool)) {
	if s.catalogCancel != nil {
		s.catalogCancel()
	}
	s.catalogSeq++
	seq := s.catalogSeq
	reqCtx, reqCancel := context.WithCancel(s.ctx)
	s.catalogCancel = reqCancel
	setStatusNode(root.Call("querySelector", "[data-soundpack-results]"), "Reading saved soundpacks…", false)

	go func() {
		defer func() {
			if s.catalogSeq == seq {
				s.catalogCancel = nil
			}
		}()
		resp, _, err := fetchJS(reqCtx, "/__soundpack-library", methodGet, nil, nil)
		if err == nil {
			err = checkResponseOKJS(reqCtx, resp)
		}
		var data []byte
		if err == nil {
			data, err = readResponseBytesJS(reqCtx, resp)
		}
		var result soundpackCatalogResponse
		if err == nil {
			err = json.Unmarshal(data, &result)
		}
		if reqCtx.Err() != nil {
			if done != nil {
				done(false)
			}
			return
		}
		if err != nil {
			if p := s.panel(); workspacePresent(p) && p.Get("open").Bool() {
				setStatusNode(p.Call("querySelector", "[data-soundpack-results]"), err.Error(), true)
			}
			if done != nil {
				done(false)
			}
			return
		}
		s.groups = map[string][]soundpackEntry{}
		s.groupOrder = s.groupOrder[:0]
		for _, entry := range result.Entries {
			if _, exists := s.groups[entry.ID]; !exists {
				s.groupOrder = append(s.groupOrder, entry.ID)
			}
			s.groups[entry.ID] = append(s.groups[entry.ID], entry)
		}
		s.removed = result.Removed
		s.unreadable = result.Unreadable
		s.loaded = true
		if p := s.panel(); workspacePresent(p) && p.Get("open").Bool() {
			s.render(p)
		}
		if done != nil {
			done(true)
		}
	}()
}

func (s *soundpackLibraryUI) renderRemoved(root js.Value) {
	archive := root.Call("querySelector", "[data-soundpack-removed]")
	archive.Set("hidden", len(s.removed) == 0)
	archive.Call("querySelector", "summary").Set("textContent", fmt.Sprintf("Removed versions (%d)", len(s.removed)))
	doc := js.Global().Get("document")
	rows := make([]any, 0, len(s.removed))
	for _, entry := range s.removed {
		short := entry.SHA256
		if len(short) > 7 {
			short = short[:7]
		}
		row := doc.Call("createElement", "li")
		label := createEl(doc, "span", soundpackTitle(entry)+" · "+s.versionLabel(entry))
		restore := createEl(doc, "button", "Restore")
		restore.Set("type", "button")
		restore.Get("dataset").Set("soundpackRestore", entry.SHA256)
		restore.Call("setAttribute", "aria-label", fmt.Sprintf("Restore %s version %s", soundpackTitle(entry), short))
		usageBtn := createEl(doc, "button", "Usage")
		usageBtn.Set("type", "button")
		usageBtn.Get("dataset").Set("soundpackArchivedUsage", entry.SHA256)
		usageBtn.Call("setAttribute", "aria-label", fmt.Sprintf("Usage for %s version %s", soundpackTitle(entry), short))
		actions := doc.Call("createElement", "div")
		actions.Call("append", usageBtn, restore)
		row.Call("append", label, actions)
		rows = append(rows, row)
	}
	archive.Call("querySelector", "ul").Call("replaceChildren", rows...)
}

func (s *soundpackLibraryUI) manageStatus(text string, isErr bool) {
	s.noticeText, s.noticeErr, s.hasNotice = text, isErr, true
	if root := s.panel(); workspacePresent(root) {
		setStatusNode(root.Call("querySelector", "[data-soundpack-manage-status]"), text, isErr)
	}
}

func (s *soundpackLibraryUI) setManagementBusy(root js.Value) {
	btns := root.Call("querySelectorAll", `.saved-soundpack-management button, [data-soundpack-action="favorite"], [data-soundpack-restore]`)
	for i := 0; i < btns.Length(); i++ {
		btns.Index(i).Set("disabled", s.managing)
	}
}

func (s *soundpackLibraryUI) manage(root js.Value, sha256 string, change map[string]any, message string, applied func(), onDone func(bool)) {
	if s.managing || sha256 == "" {
		return
	}
	s.managing = true
	s.setManagementBusy(root)
	s.manageStatus("Saving library change…", false)
	csrf := workspaceString(root.Call("querySelector", `:scope > input[name="csrf_token"]`), "value")
	payload := map[string]any{"version": 1, "sha256": sha256}
	for k, v := range change {
		payload[k] = v
	}
	body, _ := json.Marshal(payload)

	go func() {
		resp, _, err := fetchJS(s.ctx, "/__soundpack-library/manage", methodPost, map[string]string{
			"Content-Type": "application/json", "X-CSRF-Token": csrf,
		}, string(body))
		if err == nil {
			err = checkResponseOKJS(s.ctx, resp)
		}
		if s.ctx.Err() != nil {
			return
		}
		if err != nil {
			s.manageStatus(err.Error(), true)
			s.managing = false
			if p := s.panel(); workspacePresent(p) {
				s.setManagementBusy(p)
			}
			if onDone != nil {
				onDone(false)
			}
			return
		}
		if applied != nil {
			applied()
		}
		s.manageStatus(message, false)
		finish := func(ok bool) {
			if !ok {
				s.manageStatus(message+" Refresh to see the current library.", false)
			}
			s.managing = false
			if p := s.panel(); workspacePresent(p) {
				s.setManagementBusy(p)
			}
			if onDone != nil {
				onDone(true)
			}
		}
		if cur := s.panel(); workspacePresent(cur) && cur.Get("open").Bool() {
			s.refresh(cur, finish)
		} else {
			s.managing = false
			if p := s.panel(); workspacePresent(p) {
				s.setManagementBusy(p)
			}
			if onDone != nil {
				onDone(true)
			}
		}
	}()
}

func (s *soundpackLibraryUI) beginRemoval(root js.Value) {
	entry, ok := s.selectedVersion()
	if !ok {
		return
	}
	s.confirming = &entry
	s.showRemoval(root)
	soundpackAction(root, "cancel-remove").Call("focus")
}

func (s *soundpackLibraryUI) showRemoval(root js.Value) {
	if s.confirming == nil {
		return
	}
	only := len(s.groups[s.confirming.ID]) == 1
	suffix := ""
	if only {
		suffix = " This is the last active version."
	}
	root.Call("querySelector", "[data-soundpack-remove-label]").Set("textContent",
		fmt.Sprintf("Remove %s version %s from Saved soundpacks? Songs keep playing their own copy.%s", soundpackTitle(*s.confirming), s.versionLabel(*s.confirming), suffix))
	root.Call("querySelector", "[data-soundpack-confirm]").Set("hidden", false)
}

func (s *soundpackLibraryUI) cancelRemoval(root js.Value) {
	s.confirming = nil
	root.Call("querySelector", "[data-soundpack-confirm]").Set("hidden", true)
}

func (s *soundpackLibraryUI) removeVersion(root js.Value) {
	if s.confirming == nil || s.pin != s.confirming.SHA256 {
		return
	}
	entry := *s.confirming
	s.stopPreview("")
	s.manage(root, entry.SHA256, map[string]any{"removed": true}, "Version removed. Open Removed versions to restore it.", func() {
		versions := s.groups[entry.ID]
		idx := -1
		for i, v := range versions {
			if v.SHA256 == entry.SHA256 {
				idx = i
				break
			}
		}
		if s.pin == entry.SHA256 {
			s.pin = ""
			if idx > 0 {
				s.pin = versions[idx-1].SHA256
			} else if idx >= 0 && idx+1 < len(versions) {
				s.pin = versions[idx+1].SHA256
			}
		}
		if p := s.panel(); workspacePresent(p) {
			s.cancelRemoval(p)
		}
	}, func(saved bool) {
		if cur := s.panel(); saved && workspacePresent(cur) && cur.Get("open").Bool() {
			fieldKey := "search"
			if len(s.groups[s.selected]) > 0 {
				fieldKey = "version"
			}
			soundpackField(cur, fieldKey).Call("focus")
		}
	})
}

func (s *soundpackLibraryUI) play(root js.Value) {
	s.stopTrackPreview()
	if s.preview != nil {
		s.stopPreview("")
		return
	}
	audio := root.Call("querySelector", "audio")
	button := soundpackAction(root, "preview")
	status := root.Call("querySelector", "[data-soundpack-preview-status]")
	reqCtx, reqCancel := context.WithCancel(s.ctx)
	playing := &soundpackPreviewState{audio: audio, cancel: reqCancel}
	s.preview = playing
	button.Set("textContent", "Cancel preview")
	setStatusNode(status, "Loading preview…", false)
	pin := s.pin

	go func() {
		resp, _, err := fetchJS(reqCtx, "/media/saved-soundpack?sha256="+url.QueryEscape(pin), methodGet, nil, nil)
		if err == nil {
			err = checkResponseOKJS(reqCtx, resp)
		}
		var blob js.Value
		if err == nil {
			blob, err = awaitPromiseJS(reqCtx, resp.Call("blob"))
		}
		if reqCtx.Err() != nil || s.preview != playing {
			return
		}
		if err != nil {
			s.stopPreview(err.Error())
			setStatusNode(status, err.Error(), true)
			return
		}
		playing.url = js.Global().Get("URL").Call("createObjectURL", blob).String()
		audio.Set("src", playing.url)
		audio.Set("hidden", false)
		var ended js.Func
		ended = js.FuncOf(func(js.Value, []js.Value) any {
			ended.Release()
			if s.preview == playing {
				s.stopPreview("")
			}
			return nil
		})
		audio.Set("onended", ended)
		button.Set("textContent", "Stop preview")
		if _, err := awaitPromiseJS(reqCtx, audio.Call("play")); err != nil {
			if s.preview == playing {
				setStatusNode(status, "Select Play in the preview.", false)
			}
			return
		}
		if s.preview == playing {
			setStatusNode(status, "Playing preview", false)
		}
	}()
}

func usagePanel(root js.Value) js.Value {
	return root.Call("querySelector", "[data-soundpack-usage]")
}

func (s *soundpackLibraryUI) syncUsage(root js.Value) {
	details := usagePanel(root)
	form := details.Call("querySelector", ".saved-soundpack-update")
	revision := ""
	if workspacePresent(form) {
		elems := form.Get("elements")
		revision = workspaceString(elems.Get("revision"), "value") + "/" + workspaceString(elems.Get("source_revision"), "value")
	}
	var entry *soundpackEntry
	archived := false
	for i := range s.removed {
		if s.removed[i].SHA256 == s.archivedPin {
			copyEntry := s.removed[i]
			entry = &copyEntry
			archived = true
			break
		}
	}
	if entry == nil {
		if sel, ok := s.selectedVersion(); ok {
			entry = &sel
		}
	}
	prevSHA := ""
	if s.usageEntry != nil {
		prevSHA = s.usageEntry.SHA256
	}
	curSHA := ""
	if entry != nil {
		curSHA = entry.SHA256
	}
	versionChanged := curSHA != prevSHA
	changed := versionChanged || revision != s.usageRevision
	details.Set("hidden", entry == nil)
	if changed {
		if s.usageCancel != nil {
			s.usageCancel()
			s.usageCancel = nil
		}
		s.usage = nil
		if versionChanged || (s.comparison != nil && s.comparison.submitted) {
			s.closeComparison(root, false)
		} else if s.comparison != nil {
			s.resetAuditions(root)
			s.comparison.refused = false
			s.comparison.notice = "The saved song changed. Review your track selection."
		}
	}
	s.usageEntry = entry
	s.usageRevision = revision
	verText := ""
	if entry != nil {
		verText = soundpackTitle(*entry) + " · " + s.versionLabel(*entry)
		if archived {
			verText += " · Removed"
		}
	}
	details.Call("querySelector", "[data-soundpack-usage-version]").Set("textContent", verText)
	open := entry != nil && s.usageOpen
	details.Set("open", open)
	if !open {
		if changed {
			s.paintUsage(root)
		}
		return
	}
	if s.usage != nil || s.usageCancel != nil {
		s.paintUsage(root)
	} else {
		s.refreshUsage(root)
	}
}

func (s *soundpackLibraryUI) refreshUsage(root js.Value) {
	if s.usageEntry == nil {
		return
	}
	if s.usageCancel != nil {
		s.usageCancel()
	}
	s.usageSeq++
	seq := s.usageSeq
	reqCtx, reqCancel := context.WithCancel(s.ctx)
	s.usageCancel = reqCancel
	sha := s.usageEntry.SHA256
	s.usage = nil
	s.paintUsage(root)

	go func() {
		defer func() {
			if s.usageSeq == seq {
				s.usageCancel = nil
				if p := s.panel(); workspacePresent(p) && p.Get("open").Bool() {
					s.paintUsage(p)
				}
			}
		}()
		resp, _, err := fetchJS(reqCtx, "/__soundpack-library/usage?sha256="+url.QueryEscape(sha), methodGet, nil, nil)
		if err == nil {
			err = checkResponseOKJS(reqCtx, resp)
		}
		var data []byte
		if err == nil {
			data, err = readResponseBytesJS(reqCtx, resp)
		}
		if reqCtx.Err() != nil {
			return
		}
		if err != nil {
			s.usage = &soundpackUsage{Error: err.Error()}
			return
		}
		var result soundpackUsage
		if err := json.Unmarshal(data, &result); err != nil {
			s.usage = &soundpackUsage{Error: err.Error()}
			return
		}
		if result.SHA256 == sha {
			s.usage = &result
		}
	}()
}

func (s *soundpackLibraryUI) comparisonTracks() []soundpackUsageTrack {
	if s.usage == nil {
		return nil
	}
	for _, song := range s.usage.Songs {
		if song.Current {
			return song.Tracks
		}
	}
	return nil
}

func (s *soundpackLibraryUI) paintUsage(root js.Value) {
	details := usagePanel(root)
	var songs []soundpackUsageSong
	if s.usage != nil {
		songs = s.usage.Songs
	}
	trackCount := 0
	for _, song := range songs {
		trackCount += len(song.Tracks)
	}
	summaryText := "Song and track usage"
	if len(songs) > 0 {
		summaryText = fmt.Sprintf("Usage · %d %s · %d %s", len(songs), soundpackPlural(len(songs), "song", "songs"), trackCount, soundpackPlural(trackCount, "track", "tracks"))
	}
	details.Call("querySelector", "summary").Set("textContent", summaryText)
	var status string
	if s.usageCancel != nil {
		status = "Checking saved songs…"
	} else if s.usage != nil && s.usage.Error != "" {
		status = s.usage.Error
	} else if s.usage != nil {
		prefix := "No matching tracks. "
		if len(songs) > 0 {
			prefix = ""
		}
		status = fmt.Sprintf("%sChecked %d saved %s opened in this Studio profile.", prefix, s.usage.Checked, soundpackPlural(s.usage.Checked, "song", "songs"))
		if s.usage.Unavailable > 0 {
			status += fmt.Sprintf(" %d %s unavailable.", s.usage.Unavailable, soundpackPlural(s.usage.Unavailable, "song is", "songs are"))
		}
	}
	setStatusNode(details.Call("querySelector", "[data-soundpack-usage-status]"), status, s.usage != nil && s.usage.Error != "")

	hasUpdateable := false
	for _, tr := range s.comparisonTracks() {
		if tr.Updateable {
			hasUpdateable = true
			break
		}
	}
	canCompare := s.usage != nil && len(s.usage.Newer) > 0 && hasUpdateable && workspacePresent(details.Call("querySelector", ".saved-soundpack-update"))
	soundpackAction(root, "compare-mix").Set("hidden", !canCompare)

	doc := js.Global().Get("document")
	rows := make([]any, 0, len(songs))
	for _, song := range songs {
		row := doc.Call("createElement", "li")
		heading := doc.Call("createElement", "p")
		label := createEl(doc, "strong", song.Title)
		metaText := "This song"
		if !song.Current {
			parts := strings.FieldsFunc(song.Path, func(r rune) bool { return r == '/' || r == '\\' })
			if len(parts) > 2 {
				parts = parts[len(parts)-2:]
			}
			metaText = strings.Join(parts, "/")
		}
		meta := createEl(doc, "small", metaText)
		meta.Set("title", song.Path)
		heading.Call("append", label, meta)
		tracks := doc.Call("createElement", "ul")
		tracks.Call("setAttribute", "aria-label", "Tracks in "+song.Title)
		for _, tr := range song.Tracks {
			line := doc.Call("createElement", "li")
			line.Call("append", createEl(doc, "span", tr.ID))
			tracks.Call("append", line)
		}
		row.Call("append", heading, tracks)
		rows = append(rows, row)
	}
	details.Call("querySelector", ".saved-soundpack-usage-songs").Call("replaceChildren", rows...)
	s.paintComparison(root)
}

func (s *soundpackLibraryUI) openComparison(root js.Value) {
	if s.usage == nil || len(s.usage.Newer) == 0 {
		return
	}
	var updateable []soundpackUsageTrack
	for _, tr := range s.comparisonTracks() {
		if tr.Updateable {
			updateable = append(updateable, tr)
		}
	}
	if len(updateable) == 0 {
		return
	}
	active := workspaceString(root.Call("querySelector", `.saved-soundpack-load select[name="track"]`), "value")
	picked := updateable[0].ID
	for _, tr := range updateable {
		if tr.ID == active {
			picked = tr.ID
			break
		}
	}
	s.comparison = &soundpackComparison{
		tracks: map[string]bool{picked: true},
		pin:    s.usage.Newer[0].SHA256,
		mode:   "mix",
		loop:   true,
		clips:  map[string]*soundpackAuditionClip{},
	}
	s.stopPreview("")
	s.paintComparison(root)
}

func (s *soundpackLibraryUI) closeComparison(root js.Value, focus bool) {
	s.resetAuditions(root)
	s.comparison = nil
	if workspacePresent(root) {
		if dialog := root.Call("querySelector", "[data-soundpack-compare]"); workspacePresent(dialog) && dialog.Get("open").Bool() {
			dialog.Call("close")
		}
		if focus {
			if btn := soundpackAction(root, "compare-mix"); workspacePresent(btn) {
				btn.Call("focus")
			}
		}
	}
}

func (s *soundpackLibraryUI) paintComparison(root js.Value) {
	dialog := root.Call("querySelector", "[data-soundpack-compare]")
	if s.comparison == nil || !workspacePresent(dialog) {
		return
	}
	form := dialog.Call("querySelector", "form")
	var versions []soundpackEntry
	if s.usage != nil {
		versions = s.usage.Newer
	}
	tracks := s.comparisonTracks()
	if s.usage != nil && s.usage.Error == "" {
		eligible := map[string]bool{}
		for _, tr := range tracks {
			if tr.Updateable {
				eligible[tr.ID] = true
			}
		}
		for id := range s.comparison.tracks {
			if !eligible[id] {
				delete(s.comparison.tracks, id)
			}
		}
		hasPin := false
		for _, v := range versions {
			if v.SHA256 == s.comparison.pin {
				hasPin = true
				break
			}
		}
		if !hasPin {
			s.comparison.pin = ""
			if len(versions) > 0 {
				s.comparison.pin = versions[0].SHA256
			}
		}
	}
	elems := form.Get("elements")
	picker := elems.Get("soundpack_pin")
	if len(versions) > 0 {
		verRows := make([][2]string, 0, len(versions))
		for _, entry := range versions {
			verRows = append(verRows, [2]string{entry.SHA256, s.versionLabel(entry)})
		}
		setSelectOptions(picker, verRows, s.comparison.pin, "")
	} else {
		picker.Set("value", s.comparison.pin)
	}
	if s.usageEntry != nil {
		elems.Get("soundpack_from").Set("value", s.usageEntry.SHA256)
		form.Call("querySelector", "[data-soundpack-current-pin]").Set("textContent", soundpackTitle(*s.usageEntry)+" · "+s.versionLabel(*s.usageEntry))
	}
	trackList := make([]string, 0, len(s.comparison.tracks))
	for id := range s.comparison.tracks {
		trackList = append(trackList, id)
	}
	sort.Strings(trackList)
	encodedTracks, _ := json.Marshal(trackList)
	elems.Get("soundpack_tracks").Set("value", string(encodedTracks))

	count := len(s.comparison.tracks)
	if count != 1 {
		s.comparison.mode = "mix"
	}
	mode := soundpackField(root, "mode")
	mode.Call("querySelector", `option[value="solo"]`).Set("disabled", count != 1)
	mode.Set("value", s.comparison.mode)
	soundpackField(root, "start-bar").Set("value", s.comparison.bar)
	dialog.Call("querySelector", "[data-soundpack-start-bar]").Set("hidden", s.comparison.mode != "mix")
	dialog.Call("querySelector", "[data-soundpack-loop]").Set("checked", s.comparison.loop)

	eligibleCount := 0
	for _, tr := range tracks {
		if tr.Updateable {
			eligibleCount++
		}
	}
	all := dialog.Call("querySelector", "[data-soundpack-select-all]")
	all.Set("checked", count > 0 && count == eligibleCount)
	all.Set("indeterminate", count > 0 && count < eligibleCount)
	all.Set("disabled", eligibleCount == 0)
	if s.usage != nil {
		s.paintComparisonTracks(form, tracks)
	}
	countText := "Select tracks to compare."
	if count > 0 {
		countText = fmt.Sprintf("%d selected · One Undo step", count)
	}
	form.Call("querySelector", "[data-soundpack-update-count]").Set("textContent", countText)
	submit := form.Call("querySelector", `[type="submit"]`)
	canUpdate := count > 0 && len(versions) > 0 && s.usageCancel == nil
	submit.Set("disabled", !canUpdate || s.comparison.refused)
	if count == 1 {
		submit.Set("textContent", "Update 1 track")
	} else if count > 1 {
		submit.Set("textContent", fmt.Sprintf("Update %d tracks", count))
	} else {
		submit.Set("textContent", "Update tracks")
	}
	for _, act := range [2]string{"audition-current", "audition-newer"} {
		soundpackAction(root, act).Set("disabled", !canUpdate)
	}
	if !dialog.Get("open").Bool() {
		dialog.Call("showModal")
		picker.Call("focus")
		drawAuditionWave(dialog, nil, 0)
	}
	if s.trackPreview == nil {
		msg := s.comparison.notice
		if msg == "" && s.usage != nil && s.usage.Error != "" {
			msg = s.usage.Error
		}
		if msg == "" {
			if s.usageCancel != nil {
				msg = "Checking saved tracks…"
			} else {
				msg = "Compare the same passage through the saved mixer."
			}
		}
		isErr := (s.usage != nil && s.usage.Error != "") || s.comparison.refused
		setStatusNode(form.Call("querySelector", "[data-soundpack-audition-status]"), msg, isErr)
	}
}

func (s *soundpackLibraryUI) paintComparisonTracks(form js.Value, tracks []soundpackUsageTrack) {
	doc := js.Global().Get("document")
	focus := ""
	if ae := doc.Get("activeElement"); workspacePresent(ae) {
		if v := ae.Get("dataset").Get("soundpackSelectTrack"); v.Type() == js.TypeString {
			focus = v.String()
		}
	}
	rows := make([]any, 0, len(tracks))
	for _, tr := range tracks {
		row := doc.Call("createElement", "li")
		label := doc.Call("createElement", "label")
		check := doc.Call("createElement", "input")
		check.Set("type", "checkbox")
		check.Get("dataset").Set("soundpackSelectTrack", tr.ID)
		check.Set("disabled", !tr.Updateable)
		check.Set("checked", s.comparison.tracks[tr.ID])
		label.Call("append", check, createEl(doc, "span", tr.ID))
		state := ""
		if !tr.Updateable {
			state = "Direct sampler required"
		} else if tr.MixState == "muted" {
			state = "Muted in mixer"
		} else if tr.MixState == "outside_solo" {
			state = "Outside saved solo"
		}
		if state != "" {
			label.Call("append", createEl(doc, "small", state))
		}
		row.Call("append", label)
		rows = append(rows, row)
	}
	form.Call("querySelector", "[data-soundpack-compare-tracks]").Call("replaceChildren", rows...)
	if focus != "" {
		inputs := form.Call("querySelectorAll", "[data-soundpack-select-track]")
		for i := 0; i < inputs.Length(); i++ {
			inp := inputs.Index(i)
			if inp.Get("dataset").Get("soundpackSelectTrack").String() == focus {
				inp.Call("focus", map[string]any{"preventScroll": true})
				break
			}
		}
	}
}

func (s *soundpackLibraryUI) stopTrackPreview() {
	if s.trackPreview == nil {
		return
	}
	tp := s.trackPreview
	s.trackPreview = nil
	if tp.cancel != nil {
		tp.cancel()
	}
	tp.audio.Call("pause")
	tp.button.Call("setAttribute", "aria-pressed", "false")
}

func (s *soundpackLibraryUI) resetAuditions(root js.Value) {
	s.stopTrackPreview()
	if s.comparison != nil {
		for _, clip := range s.comparison.clips {
			revokeObjectURL(clip.URL)
		}
		s.comparison.clips = map[string]*soundpackAuditionClip{}
	}
	if !workspacePresent(root) {
		return
	}
	dialog := root.Call("querySelector", "[data-soundpack-compare]")
	if !workspacePresent(dialog) {
		return
	}
	audio := dialog.Call("querySelector", "audio")
	audio.Call("pause")
	audio.Set("ontimeupdate", js.Null())
	audio.Set("onended", js.Null())
	audio.Call("removeAttribute", "src")
	audio.Call("load")
	audio.Set("hidden", true)
	drawAuditionWave(dialog, nil, 0)
}

func parseAuditionWave(data []byte) *soundpackAuditionClip {
	const numBins = 256
	peaks := make([]float32, numBins)
	if len(data) <= 44 {
		return &soundpackAuditionClip{Peaks: peaks}
	}
	frames := (len(data) - 44) / 8
	sampleRate := binary.LittleEndian.Uint32(data[24:28])
	for i := 0; i < frames; i++ {
		bin := (i * numBins) / frames
		at := 44 + i*8
		l := float32(math.Abs(float64(math.Float32frombits(binary.LittleEndian.Uint32(data[at : at+4])))))
		r := float32(math.Abs(float64(math.Float32frombits(binary.LittleEndian.Uint32(data[at+4 : at+8])))))
		if l > peaks[bin] {
			peaks[bin] = l
		}
		if r > peaks[bin] {
			peaks[bin] = r
		}
	}
	var dur float64
	if sampleRate > 0 {
		dur = float64(frames) / float64(sampleRate)
	}
	return &soundpackAuditionClip{Peaks: peaks, Duration: dur}
}

func drawAuditionWave(dialog js.Value, clip *soundpackAuditionClip, position float64) {
	canvas := dialog.Call("querySelector", "canvas")
	if !workspacePresent(canvas) {
		return
	}
	ctx := canvas.Call("getContext", "2d")
	if ctx.IsNull() || ctx.IsUndefined() {
		return
	}
	width := canvas.Get("width").Float()
	height := canvas.Get("height").Float()
	styles := js.Global().Call("getComputedStyle", canvas)
	accent := styles.Call("getPropertyValue", "--mint").String()
	muted := styles.Call("getPropertyValue", "--muted").String()
	border := styles.Call("getPropertyValue", "--border").String()
	amber := styles.Call("getPropertyValue", "--amber").String()
	ctx.Call("clearRect", 0, 0, width, height)
	ctx.Set("fillStyle", border)
	ctx.Call("fillRect", 0, height/2, width, 2)
	if clip == nil || len(clip.Peaks) == 0 {
		return
	}
	dx := width / float64(len(clip.Peaks))
	playhead := 0.0
	if clip.Duration > 0 {
		playhead = position / clip.Duration * width
	}
	barW := math.Max(1, dx-1)
	for i, peak := range clip.Peaks {
		extent := math.Max(1, clampFloat(float64(peak), 0, 1)*height*0.48)
		if float64(i)*dx <= playhead {
			ctx.Set("fillStyle", accent)
		} else {
			ctx.Set("fillStyle", muted)
		}
		ctx.Call("fillRect", float64(i)*dx, height/2-extent, barW, 2*extent)
	}
	ctx.Set("fillStyle", amber)
	ctx.Call("fillRect", playhead, 0, 2, height)
}

func pauseSongForAudition(ctx context.Context, form js.Value) error {
	resp, _, err := fetchJS(ctx, "/api/transport", methodGet, nil, nil)
	if err == nil {
		err = checkResponseOKJS(ctx, resp)
	}
	if err != nil {
		return err
	}
	data, err := readResponseBytesJS(ctx, resp)
	if err != nil {
		return err
	}
	var state struct {
		Playing        bool `json:"playing"`
		BrowserPlaying bool `json:"browserPlaying"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	if !state.Playing && !state.BrowserPlaying {
		return nil
	}
	elems := form.Get("elements")
	csrf := workspaceString(elems.Get("csrf_token"), "value")
	rev := workspaceString(elems.Get("revision"), "value")
	body := url.Values{"action": {"pause"}, "revision": {rev}, "csrf_token": {csrf}}.Encode()
	pauseResp, _, err := fetchJS(ctx, "/__actions/transport", methodPost, map[string]string{
		"Accept": "application/json", "Content-Type": "application/x-www-form-urlencoded", "X-CSRF-Token": csrf,
	}, body)
	if err != nil {
		return err
	}
	if !pauseResp.Get("ok").Bool() {
		msg := "Pause Studio playback to hear the audition."
		if obj, err := awaitPromiseJS(ctx, pauseResp.Call("json")); err == nil && workspacePresent(obj) {
			if m := workspaceString(obj, "message"); m != "" {
				msg = m
			} else if e := workspaceString(obj, "error"); e != "" {
				msg = e
			}
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

func (s *soundpackLibraryUI) auditionTrack(root js.Value, version string) {
	if s.comparison == nil || len(s.comparison.tracks) == 0 {
		return
	}
	button := soundpackAction(root, "audition-"+version)
	form := button.Get("form")
	status := form.Call("querySelector", "[data-soundpack-audition-status]")
	audio := form.Call("querySelector", "audio")
	if s.comparison.mode == "mix" && !soundpackField(root, "start-bar").Call("reportValidity").Bool() {
		return
	}
	if s.trackPreview != nil && s.trackPreview.button.Equal(button) && (!audio.Get("paused").Bool() || s.trackPreview.clip == nil) {
		s.stopTrackPreview()
		setStatusNode(status, "Audition paused.", false)
		return
	}
	position := 0.0
	if audio.Call("getAttribute", "src").Type() == js.TypeString {
		if cur := audio.Get("currentTime").Float(); !math.IsNaN(cur) && !math.IsInf(cur, 0) {
			position = cur
		}
	}
	s.stopTrackPreview()
	s.stopPreview("")
	reqCtx, reqCancel := context.WithCancel(s.ctx)
	playing := &soundpackTrackPreview{audio: audio, button: button, cancel: reqCancel}
	s.trackPreview = playing
	button.Call("setAttribute", "aria-pressed", "true")
	s.comparison.notice = ""
	if version == "newer" {
		setStatusNode(status, "Checking and rendering the newer version…", false)
	} else {
		setStatusNode(status, "Rendering the current version…", false)
	}

	elems := form.Get("elements")
	csrf := workspaceString(elems.Get("csrf_token"), "value")
	fromSHA := workspaceString(elems.Get("soundpack_from"), "value")
	pinSHA := workspaceString(elems.Get("soundpack_pin"), "value")
	rev := workspaceString(elems.Get("revision"), "value")
	srcRev := workspaceString(elems.Get("source_revision"), "value")
	fromBar := 0
	if s.comparison.mode == "mix" {
		fromBar, _ = strconv.Atoi(s.comparison.bar)
	}
	trackList := make([]string, 0, len(s.comparison.tracks))
	for id := range s.comparison.tracks {
		trackList = append(trackList, id)
	}
	sort.Strings(trackList)
	comp := s.comparison

	go func() {
		fail := func(err error) {
			if s.trackPreview != playing {
				return
			}
			s.stopTrackPreview()
			comp.notice = err.Error()
			setStatusNode(status, err.Error(), true)
			if comp.refused {
				form.Call("querySelector", `[type="submit"]`).Set("disabled", true)
			}
		}

		clip := comp.clips[version]
		if clip == nil {
			reqBody, _ := json.Marshal(map[string]any{
				"version": 1, "action": version, "tracks": trackList, "mode": comp.mode,
				"from_bar": fromBar, "from_sha256": fromSHA, "sha256": pinSHA,
				"revision": rev, "source_revision": srcRev,
			})
			resp, _, err := fetchJS(reqCtx, "/__soundpack-library/audition", methodPost, map[string]string{
				"Content-Type": "application/json", "X-CSRF-Token": csrf,
			}, string(reqBody))
			if err != nil {
				if reqCtx.Err() == nil {
					fail(err)
				}
				return
			}
			if !resp.Get("ok").Bool() {
				if version == "newer" {
					if obj, jErr := awaitPromiseJS(reqCtx, resp.Call("clone").Call("json")); jErr == nil && workspacePresent(obj) {
						if workspaceString(obj, "reason") == "result_invalid" {
							comp.refused = true
						}
					}
				}
				if reqCtx.Err() != nil {
					return
				}
				fail(fmt.Errorf("%s", readResponseErrorJS(reqCtx, resp)))
				return
			}
			data, err := readResponseBytesJS(reqCtx, resp)
			if err != nil || reqCtx.Err() != nil {
				if reqCtx.Err() == nil {
					fail(err)
				}
				return
			}
			clip = parseAuditionWave(data)
			u8 := js.Global().Get("Uint8Array").New(len(data))
			js.CopyBytesToJS(u8, data)
			blob := js.Global().Get("Blob").New([]any{u8}, map[string]any{"type": "audio/wav"})
			clip.URL = js.Global().Get("URL").Call("createObjectURL", blob).String()
			headers := resp.Get("headers")
			if lbl := headers.Call("get", "X-Cicada-Audition"); lbl.Type() == js.TypeString && lbl.String() != "" {
				clip.Label = lbl.String()
			} else {
				clip.Label = "Track audition"
			}
			if np := headers.Call("get", "X-Cicada-Audition-No-Part"); np.Type() == js.TypeString {
				clip.WithoutPart = np.String()
			}
			comp.clips[version] = clip
			if version == "newer" {
				comp.refused = false
			}
		}

		if err := pauseSongForAudition(reqCtx, form); err != nil {
			if reqCtx.Err() == nil {
				fail(err)
			}
			return
		}
		if reqCtx.Err() != nil || s.trackPreview != playing {
			return
		}
		playing.clip = clip
		dialog := elClosest(form, "dialog")
		if curSrc := audio.Call("getAttribute", "src"); curSrc.Type() != js.TypeString || curSrc.String() != clip.URL {
			audio.Set("src", clip.URL)
			audio.Set("currentTime", math.Min(position, math.Max(0, clip.Duration-0.01)))
		}
		audio.Set("loop", comp.loop)
		audio.Set("hidden", false)
		var onTime, onEnd js.Func
		onTime = js.FuncOf(func(js.Value, []js.Value) any {
			drawAuditionWave(dialog, clip, audio.Get("currentTime").Float())
			return nil
		})
		onEnd = js.FuncOf(func(js.Value, []js.Value) any {
			button.Call("setAttribute", "aria-pressed", "false")
			return nil
		})
		audio.Set("ontimeupdate", onTime)
		audio.Set("onended", onEnd)
		drawAuditionWave(dialog, clip, position)
		noPartSuffix := ""
		if clip.WithoutPart != "" {
			noPartSuffix = " · No part here for " + strings.ReplaceAll(clip.WithoutPart, ",", ", ")
		}
		label := fmt.Sprintf("%s · %.1f s%s", clip.Label, clip.Duration, noPartSuffix)
		comp.notice = label
		setStatusNode(status, label, false)
		if _, err := awaitPromiseJS(reqCtx, audio.Call("play")); err != nil && s.trackPreview == playing {
			setStatusNode(status, label+" · select Play to listen.", false)
		}
	}()
}

func (s *soundpackLibraryUI) bind() {
	doc := js.Global().Get("document")
	win := js.Global().Get("window")

	s.eb.capture(doc, "toggle", func(ev js.Value) {
		root := ev.Get("target")
		if elMatches(root, "[data-soundpack-usage]") {
			lib := elClosest(root, soundpackLibrarySelector)
			if !root.Get("hidden").Bool() && workspacePresent(lib) && lib.Get("open").Bool() {
				s.usageOpen = root.Get("open").Bool()
				if s.usageOpen && s.usage == nil && s.usageCancel == nil {
					s.refreshUsage(lib)
				}
				if !s.usageOpen {
					s.closeComparison(lib, false)
				}
			}
			return
		}
		if !elMatches(root, soundpackLibrarySelector) {
			return
		}
		s.opened = root.Get("open").Bool()
		if !s.opened {
			s.stopPreview("")
			s.closeComparison(root, false)
			s.cancelRemoval(root)
			return
		}
		soundpackField(root, "search").Set("value", s.query)
		if s.loaded {
			s.render(root)
		}
		s.refresh(root, nil)
	})

	s.eb.on(doc, "input", func(ev js.Value) {
		inp := ev.Get("target")
		if !workspacePresent(inp) || inp.Get("dataset").Type() != js.TypeObject {
			return
		}
		field := inp.Get("dataset").Get("soundpackField")
		if field.Type() != js.TypeString {
			return
		}
		switch field.String() {
		case "search":
			s.query = inp.Get("value").String()
			if s.loaded {
				s.render(elClosest(inp, soundpackLibrarySelector))
			}
		case "display_name":
			s.draftName, s.hasDraftName = inp.Get("value").String(), true
		case "tags":
			s.draftTags, s.hasDraftTags = inp.Get("value").String(), true
		}
	})

	s.eb.on(doc, "change", func(ev js.Value) {
		inp := ev.Get("target")
		root := elClosest(inp, soundpackLibrarySelector)
		if !workspacePresent(root) {
			return
		}
		ds := inp.Get("dataset")
		field := ""
		if v := ds.Get("soundpackField"); v.Type() == js.TypeString {
			field = v.String()
		}
		switch {
		case field == "version":
			s.stopPreview("")
			s.archivedPin = ""
			s.pin = inp.Get("value").String()
			s.showSelection(root)
		case field == "filter-tag":
			s.tag = inp.Get("value").String()
			s.render(root)
		case s.comparison != nil && workspacePresent(elClosest(inp, "[data-soundpack-compare]")):
			if domHas(inp, "data-soundpack-loop") {
				checked := inp.Get("checked").Bool()
				s.comparison.loop = checked
				inp.Get("form").Call("querySelector", "audio").Set("loop", checked)
				return
			}
			s.resetAuditions(root)
			s.comparison.notice = ""
			inp.Get("form").Call("querySelector", "[data-workspace-action-error]").Set("textContent", "")
			if field == "upgrade-version" {
				s.comparison.pin = inp.Get("value").String()
				s.comparison.refused = false
			} else if field == "mode" {
				s.comparison.mode = inp.Get("value").String()
			} else if field == "start-bar" {
				s.comparison.bar = inp.Get("value").String()
			} else if domHas(inp, "data-soundpack-select-all") {
				checked := inp.Get("checked").Bool()
				s.comparison.tracks = map[string]bool{}
				if checked {
					for _, tr := range s.comparisonTracks() {
						if tr.Updateable {
							s.comparison.tracks[tr.ID] = true
						}
					}
				}
				s.comparison.refused = false
			} else if selTrack := ds.Get("soundpackSelectTrack"); selTrack.Type() == js.TypeString && selTrack.String() != "" {
				if inp.Get("checked").Bool() {
					s.comparison.tracks[selTrack.String()] = true
				} else {
					delete(s.comparison.tracks, selTrack.String())
				}
				s.comparison.refused = false
			}
			s.paintComparison(root)
		}
	})

	s.eb.on(doc, "click", func(ev js.Value) {
		btn := elClosest(ev.Get("target"), "button")
		root := elClosest(btn, soundpackLibrarySelector)
		if !workspacePresent(root) {
			return
		}
		ds := btn.Get("dataset")
		if id := ds.Get("soundpackId"); id.Type() == js.TypeString && id.String() != "" {
			if s.selected != id.String() {
				s.stopPreview("")
				s.pin = ""
			}
			s.archivedPin = ""
			s.selected = id.String()
			s.showSelection(root)
			return
		}
		if ap := ds.Get("soundpackArchivedUsage"); ap.Type() == js.TypeString && ap.String() != "" {
			s.archivedPin = ap.String()
			s.usageOpen = true
			s.syncUsage(root)
			usagePanel(root).Call("querySelector", "summary").Call("focus")
			return
		}
		if tg := ds.Get("soundpackTag"); tg.Type() == js.TypeString && tg.String() != "" {
			if s.tag == tg.String() {
				s.tag = ""
			} else {
				s.tag = tg.String()
			}
			s.render(root)
			soundpackField(root, "filter-tag").Call("focus")
			return
		}
		if rp := ds.Get("soundpackRestore"); rp.Type() == js.TypeString && rp.String() != "" {
			for _, item := range s.removed {
				if item.SHA256 == rp.String() {
					restored := item
					s.manage(root, restored.SHA256, map[string]any{"removed": false}, "Version restored.", func() {
						s.stopPreview("")
						if s.archivedPin == restored.SHA256 {
							s.archivedPin = ""
						}
						s.selected = restored.ID
						s.pin = restored.SHA256
					}, nil)
					break
				}
			}
			return
		}
		act := ""
		if v := ds.Get("soundpackAction"); v.Type() == js.TypeString {
			act = v.String()
		}
		switch act {
		case "preview":
			s.play(root)
		case "refresh":
			s.refresh(root, nil)
		case "refresh-usage":
			s.stopTrackPreview()
			s.refreshUsage(root)
		case "compare-mix":
			s.openComparison(root)
		case "audition-current":
			s.auditionTrack(root, "current")
		case "audition-newer":
			s.auditionTrack(root, "newer")
		case "cancel-compare":
			s.closeComparison(root, true)
		case "favorite":
			if entry, ok := s.selectedVersion(); ok {
				msg := "Added to favorites."
				if entry.Favorite {
					msg = "Removed from favorites."
				}
				s.manage(root, entry.SHA256, map[string]any{"favorite": !entry.Favorite}, msg, nil, nil)
			}
		case "filter-favorites":
			s.favoritesOnly = !s.favoritesOnly
			s.render(root)
		case "remove":
			s.beginRemoval(root)
		case "cancel-remove":
			s.cancelRemoval(root)
			soundpackAction(root, "remove").Call("focus")
		case "confirm-remove":
			s.removeVersion(root)
		}
	})

	s.eb.capture(doc, "submit", func(ev js.Value) {
		form := ev.Get("target")
		if !workspacePresent(form) {
			return
		}
		if ds := form.Get("dataset"); ds.Type() == js.TypeObject {
			if key := ds.Get("soundpackEdit"); key.Type() == js.TypeString && key.String() != "" {
				ev.Call("preventDefault")
				ev.Call("stopImmediatePropagation")
				entry, ok := s.selectedVersion()
				if !ok {
					return
				}
				root := elClosest(form, soundpackLibrarySelector)
				k := key.String()
				raw := soundpackField(root, k).Get("value").String()
				var newVal any
				msg := "Soundpack renamed."
				if k == "tags" {
					msg = "Tags saved."
					var out []string
					for _, part := range strings.Split(raw, ",") {
						if t := strings.TrimSpace(part); t != "" {
							out = append(out, t)
						}
					}
					if out == nil {
						out = []string{}
					}
					newVal = out
				} else {
					newVal = strings.TrimSpace(raw)
				}
				s.manage(root, entry.SHA256, map[string]any{k: newVal}, msg, func() {
					if s.draftID == entry.ID {
						if k == "display_name" && s.hasDraftName && s.draftName == raw {
							s.hasDraftName = false
						} else if k == "tags" && s.hasDraftTags && s.draftTags == raw {
							s.hasDraftTags = false
						}
					}
				}, nil)
				return
			}
		}
		if !elMatches(form, ".saved-soundpack-load, .saved-soundpack-update") {
			return
		}
		if workspaceAttr(form, "data-gosx-form-state") == "pending" || workspacePresent(form.Call("querySelector", "[data-workspace-pending]")) {
			ev.Call("preventDefault")
			ev.Call("stopImmediatePropagation")
			return
		}
		s.stopPreview("")
		if s.comparison != nil && elMatches(form, ".saved-soundpack-update") {
			s.comparison.submitted = true
			s.resetAuditions(elClosest(form, soundpackLibrarySelector))
			form.Call("querySelector", "[data-workspace-action-error]").Set("textContent", "")
		}
	})

	s.eb.capture(doc, "cancel", func(ev js.Value) {
		target := ev.Get("target")
		if elMatches(target, "[data-soundpack-compare]") {
			ev.Call("preventDefault")
			s.closeComparison(elClosest(target, soundpackLibrarySelector), true)
		}
	})

	s.eb.capture(doc, "keydown", func(ev js.Value) {
		group := elClosest(ev.Get("target"), "[data-soundpack-confirm]")
		if workspaceString(ev, "key") != "Escape" || !workspacePresent(group) || s.managing {
			return
		}
		ev.Call("preventDefault")
		ev.Call("stopImmediatePropagation")
		root := elClosest(group, soundpackLibrarySelector)
		s.cancelRemoval(root)
		soundpackAction(root, "remove").Call("focus")
	})

	s.removeUpdated = workspaceUpdated.add(func() {
		root := s.panel()
		if s.preview != nil && (!s.preview.audio.Get("isConnected").Bool() || s.preview.audio.Call("getAttribute", "src").Type() != js.TypeString) {
			s.stopPreview("")
		}
		if s.trackPreview != nil && (!s.trackPreview.audio.Get("isConnected").Bool() || (s.trackPreview.clip != nil && s.trackPreview.audio.Call("getAttribute", "src").Type() != js.TypeString)) {
			s.stopTrackPreview()
		}
		if !s.opened || !workspacePresent(root) {
			return
		}
		root.Set("open", true)
		soundpackField(root, "search").Set("value", s.query)
		if s.loaded {
			s.render(root)
		}
	})

	s.eb.on(win, "pagehide", func(js.Value) {
		if s.catalogCancel != nil {
			s.catalogCancel()
		}
		if s.usageCancel != nil {
			s.usageCancel()
		}
		s.stopPreview("")
		s.resetAuditions(s.panel())
	})
}
