package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

// Only controls may follow a redirect. Never copy a POST token, review
// receipt, project revision, file contents or unrecognized input into a URL.
func deskValues(input url.Values) url.Values {
	q := url.Values{}
	for _, key := range []string{"preset", "patch", "phrase", "instrument", "chain", "colour", "motion", "level", "pan", "plate", "delay", "attack", "release", "title", "id", "back", "destination", "prefix", "new_track", "keepphrase", "keepmaster"} {
		if input.Has(key) {
			q.Set(key, input.Get(key))
		}
	}
	for i := range production.MaxInserts {
		key := deskInsertKey(i)
		if input.Has(key) {
			q.Set(key, input.Get(key))
		}
	}
	return q
}

func (s *studioApp) openDeskPatch(ctx *server.Context, back string, v workspace) gosx.Node {
	r := ctx.Request
	fail := func(message string) gosx.Node {
		ctx.SetStatus(http.StatusUnprocessableEntity)
		return studioToolPage("Open patch", back, toolStatus(message), deskLink(productionPath, "Return to Sound desk"))
	}
	var p production.Patch
	var err error
	if code := strings.TrimSpace(r.PostFormValue("code")); code != "" {
		p, err = production.ReadPatch(strings.NewReader(code))
	} else {
		f, _, e := r.FormFile("patch_file")
		if e != nil {
			return fail("Choose a patch JSON file, Sound desk ZIP or paste a code.")
		}
		defer f.Close()
		p, err = production.ReadPatch(f)
	}
	if err != nil {
		return fail(err.Error())
	}
	q, err := s.deskDraft(r, v, p, url.Values{"back": {back}, "destination": {r.PostFormValue("destination")}})
	if err != nil {
		return fail(err.Error())
	}
	ctx.Header().Set("Location", productionPath+"?"+q.Encode())
	ctx.SetStatus(http.StatusSeeOther)
	return gosx.Fragment()
}

func deskLink(href, label string) gosx.Node {
	return gosx.El("a", gosx.Attrs(gosx.Attr("href", href), gosx.BoolAttr("data-gosx-native")), gosx.Text(label))
}

func deskDestinations(v workspace, editor bool, q url.Values, p production.Patch) gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	if !editor {
		return el("p", as(a("class", "desk-targets")), txt("Ask a session editor to apply this patch. You can still audition and save it."))
	}
	if v.Project == nil || !v.Valid {
		return el("p", as(a("class", "desk-targets")), txt("Resolve the score errors to use the patch in this session."))
	}
	name := q.Get("new_track")
	if name == "" {
		root := "layer_" + strings.ReplaceAll(p.ID, "-", "_")
		name = root
		used := map[string]bool{}
		for _, t := range v.Project.Tracks {
			used[t.ID] = true
		}
		for i := 2; used[name]; i++ {
			name = fmt.Sprintf("%s_%d", root, i)
		}
	}
	var options []gosx.Node
	for _, track := range v.Project.Tracks {
		attrs := as(a("value", track.ID))
		if track.ID == q.Get("destination") {
			attrs = append(attrs, gosx.BoolAttr("selected"))
		}
		options = append(options, el("option", attrs, txt(track.ID+" · "+track.Kind)))
	}
	var existing gosx.Node
	if len(options) > 0 {
		existing = el("div", as(a("class", "desk-existing")),
			field("Existing track", el("select", as(a("name", "destination")), gosx.Fragment(options...))),
			el("div", submit("action", "voice", "Change voice"), el("p", txt("Keep the notes, inserts, sends, level and pan."))),
			el("div", submit("action", "rack", "Append effects"), el("p", txt("Add inserts and sends. Keep the instrument."))))
	}
	attrs := as(a("class", "desk-targets"))
	if q.Get("destination") != "" {
		attrs = append(attrs, gosx.BoolAttr("open"))
	}
	phraseAttrs := as(a("type", "checkbox"), a("name", "keepphrase"), a("value", "yes"))
	if q.Get("keepphrase") == "yes" {
		phraseAttrs = append(phraseAttrs, gosx.BoolAttr("checked"))
	}
	masterOption := gosx.Fragment()
	if len(p.Effects()) > 0 {
		masterAttrs := as(a("type", "checkbox"), a("name", "keepmaster"), a("value", "yes"))
		if q.Get("keepmaster") == "yes" {
			masterAttrs = append(masterAttrs, gosx.BoolAttr("checked"))
		}
		masterOption = el("label", el("input", masterAttrs), txt("Append Sound desk’s mastering chain after existing master inserts"))
	}
	return el("details", attrs,
		el("summary", txt("Use in this session")),
		hidden("revision", v.Revision), hidden("source_revision", v.SourceRevision), hidden("generation", v.Generation),
		el("p", txt("Review the score changes first. Phrase and master processing are optional.")),
		el("label", el("input", phraseAttrs), txt("Keep the two-bar audition phrase as editable notes in the song")),
		el("p", txt("Phrase timing fits two bars of the session meter. Pitches and velocities stay the same.")),
		masterOption,
		el("div", as(a("class", "desk-target-grid")),
			el("div", field("New track", textInput("new_track", name)), submit("action", "new", "Add instrument"), el("p", txt("Copy the sound and its mix to an empty track. Play it live or add notes."))),
			existing),
		field("Name prefix", el("input", as(a("name", "prefix"), a("value", q.Get("prefix")), a("maxlength", "40"), a("placeholder", "Defaults to the track name")))),
		el("p", txt("Choose a different prefix to use another copy on the same track.")))
}

type deskReview struct {
	Patch                                production.Patch
	Target                               production.Target
	Revision, SourceRevision, Generation string
	Return                               string
}

func (d deskReview) current(v workspace) bool {
	return d.Revision != "" && d.Revision == v.Revision && d.SourceRevision != "" && d.SourceRevision == v.SourceRevision && d.Generation != "" && d.Generation == v.Generation
}

func (d deskReview) envelope() (edit.Envelope, error) {
	env, err := production.SessionEdit(d.Patch, d.Target)
	env.Revision, env.SourceRevision, env.Generation = d.Revision, d.SourceRevision, d.Generation
	return env, err
}

func deskReviewError(ctx *server.Context, back, resume string, status int, message string) gosx.Node {
	ctx.SetStatus(status)
	return studioToolPage("Review patch", back, toolStatus(message), deskLink(resume, "Return to Sound desk"))
}

const deskExpired = "The session changed since this preview. Review the patch against the current score."

func (s *studioApp) reviewDeskEdit(ctx *server.Context, back string, v workspace, editor bool, p production.Patch, q url.Values) gosx.Node {
	r := ctx.Request
	d := deskReview{Patch: p, Revision: r.PostFormValue("revision"), SourceRevision: r.PostFormValue("source_revision"), Generation: r.PostFormValue("generation"), Return: productionPath + "?" + q.Encode()}
	fail := func(status int, msg string) gosx.Node { return deskReviewError(ctx, back, d.Return, status, msg) }
	if !editor {
		return fail(http.StatusForbidden, "Editing access is required to change the session.")
	}
	if !d.current(v) || v.Project == nil || !v.Valid {
		return fail(http.StatusConflict, deskExpired)
	}
	d.Target = production.Target{Mode: r.PostFormValue("action"), Track: q.Get("destination"), Prefix: strings.TrimSpace(q.Get("prefix")), KeepPhrase: r.PostFormValue("keepphrase") == "yes", KeepMaster: r.PostFormValue("keepmaster") == "yes"}
	if d.Target.KeepPhrase {
		d.Target.SetSessionProject(v.Project)
	}
	oldVoice := ""
	if d.Target.Mode == "new" {
		d.Target.Track = strings.TrimSpace(q.Get("new_track"))
	} else {
		for _, track := range v.Project.Tracks {
			if d.Target.Track == track.ID {
				oldVoice = track.Kind
				break
			}
		}
		if oldVoice == "" {
			return fail(http.StatusUnprocessableEntity, "Choose an existing track.")
		}
	}
	var changes, drops []string
	var result struct {
		Diff           string
		Valid, DryRun  bool
		Revision       string
		SourceRevision string `json:"source_revision"`
	}
	// Get each concrete refusal from the editor before allowing that one
	// exception in the dry run. The write still needs explicit consent.
	for {
		env, err := d.envelope()
		if err != nil {
			return fail(http.StatusUnprocessableEntity, err.Error())
		}
		env.DryRun = true
		err = s.backend.call(r.Context(), http.MethodPost, "/api/intents", env, &result)
		if err == nil {
			break
		}
		var problem *backendError
		var refusal struct {
			Reason string
			Uses   []string
		}
		if errors.As(err, &problem) && problem.Status == http.StatusConflict {
			return fail(http.StatusConflict, deskExpired)
		}
		if d.Target.Mode == "voice" && problem != nil && problem.Status == http.StatusUnprocessableEntity && json.Unmarshal(problem.Data, &refusal) == nil && len(refusal.Uses) > 0 {
			switch {
			case refusal.Reason == "voice_params_unsupported" && !d.Target.DropParams:
				drops, d.Target.DropParams = refusal.Uses, true
				continue
			case refusal.Reason == "voice_changes_sound" && !d.Target.AcceptChanges:
				changes, d.Target.AcceptChanges = refusal.Uses, true
				continue
			}
		}
		return fail(http.StatusUnprocessableEntity, err.Error())
	}
	if !result.Valid || !result.DryRun || result.Revision != d.Revision || result.SourceRevision != d.SourceRevision || result.Diff == "" {
		return fail(http.StatusConflict, deskExpired)
	}
	data, err := json.Marshal(d)
	if err != nil {
		return fail(http.StatusUnprocessableEntity, err.Error())
	}
	id, err := s.storeFileDraft(string(data), d.Revision, workspaceOwner(r), "desk-review", d.Target.Track)
	if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	consent := func(name, label string, uses []string) gosx.Node {
		if len(uses) == 0 {
			return gosx.Fragment()
		}
		var items []gosx.Node
		for _, use := range uses {
			items = append(items, el("li", txt(use)))
		}
		return el("section", as(a("class", "desk-consent")), el("ul", gosx.Fragment(items...)), el("label",
			el("input", as(a("type", "checkbox"), a("name", name), a("value", "yes"), gosx.BoolAttr("required"))), txt(label)))
	}
	what := map[string]string{
		"new":   "Add " + p.Instrument + " and its mix to a new, empty track.",
		"voice": "Replace " + oldVoice + " with " + p.Instrument + ". Keep the mixer settings.",
		"rack":  "Append the patch’s effects. Keep " + oldVoice + " and the existing inserts.",
	}[d.Target.Mode]
	if d.Target.KeepPhrase {
		what += " Add the two-bar audition phrase to the song."
	}
	if d.Target.KeepMaster {
		what += " Append the Sound desk mastering chain to the master."
	}
	var monitor gosx.Node
	if d.Target.Mode != "new" {
		monitor = deskMonitorPanel(ctx, id)
	}
	return studioToolPage("Review patch", back,
		el("section", as(a("class", "desk-review")),
			el("small", txt(p.Title+"  →  "+d.Target.Track)), el("h2", txt(what)),
			el("p", txt("No changes saved yet. Applying this patch creates one Undo step.")),
			monitor, el("form", as(a("action", productionPath), a("method", "post"), gosx.BoolAttr("data-gosx-native")),
				hidden("csrf_token", session.Token(r)), hidden("back", back), hidden("review", id),
				consent("drop", "Remove these unsupported voice settings", drops), consent("accept", "Accept these changes to what the track plays", changes),
				el("footer", submit("action", "apply", "Apply to session"), deskLink(d.Return, "Keep editing"))),
			el("h3", txt("Score changes")), deskDiff(result.Diff)))
}

func deskDiff(diff string) gosx.Node {
	var lines []gosx.Node
	for _, line := range strings.Split(strings.TrimSuffix(diff, "\n"), "\n") {
		class := ""
		if strings.HasPrefix(line, "+") {
			class = "addition"
		}
		if strings.HasPrefix(line, "-") {
			class = "deletion"
		}
		lines = append(lines, gosx.El("span", gosx.Attrs(gosx.Attr("class", class)), gosx.Text(line+"\n")))
	}
	return gosx.El("pre", gosx.Attrs(gosx.Attr("class", "desk-diff"), gosx.Attr("tabindex", "0")), gosx.Fragment(lines...))
}

func (s *studioApp) applyDeskReview(ctx *server.Context, back string, v workspace, editor bool) gosx.Node {
	r := ctx.Request
	d := deskReview{Return: productionPath}
	fail := func(status int, msg string) gosx.Node { return deskReviewError(ctx, back, d.Return, status, msg) }
	if !editor {
		return fail(http.StatusForbidden, "Editing access is required to change the session.")
	}
	saved, ok := s.draft(r.PostFormValue("review"), workspaceOwner(r))
	if !ok || saved.Kind != "desk-review" || json.Unmarshal([]byte(saved.Source), &d) != nil {
		return fail(http.StatusConflict, "The preview expired. Review this patch again.")
	}
	if !d.current(v) {
		return fail(http.StatusConflict, deskExpired)
	}
	if d.Target.DropParams && r.PostFormValue("drop") != "yes" || d.Target.AcceptChanges && r.PostFormValue("accept") != "yes" {
		return fail(http.StatusUnprocessableEntity, "Review and confirm each change to the track first.")
	}
	env, err := d.envelope()
	if err != nil {
		return fail(http.StatusUnprocessableEntity, err.Error())
	}
	request := withWritePreconditions(r.Context(), d.Revision, d.SourceRevision, d.Generation)
	if err := s.backend.call(request, http.MethodPost, "/api/intents", env, nil); err != nil {
		var problem *backendError
		if errors.As(err, &problem) && problem.Status == http.StatusConflict {
			return fail(http.StatusConflict, deskExpired)
		}
		return fail(http.StatusUnprocessableEntity, err.Error())
	}
	from, _ := url.Parse(back)
	q := from.Query()
	q.Set("dock", "device")
	q.Set("region", "detail")
	q.Set("deviceTrack", d.Target.Track)
	return studioToolRedirect(ctx, "/studio?"+q.Encode(), fmt.Sprintf("%s applied to %s · Undo restores the previous session", d.Patch.Title, d.Target.Track))
}
