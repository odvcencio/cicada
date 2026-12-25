package main

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"m31labs.dev/cicada/internal/mastercheck"
	"m31labs.dev/gosx"
	"m31labs.dev/gosx/server"
	"m31labs.dev/gosx/session"
)

const (
	masterCheckPath            = "/studio/master-check"
	masterCheckMaxFileBytes    = 64 << 20
	masterCheckMaxRequestBytes = 2*masterCheckMaxFileBytes + (1 << 20)
)

// Master Check accepts uploaded WAVs or a delivery from the private export
// service. A posted delivery ID is never interpreted as a filesystem path.
func (s *studioApp) masterCheckPage(ctx *server.Context) gosx.Node {
	ctx.NoStore()
	ctx.SetLanguage("en")
	ctx.AddHead(server.Stylesheet("/studio.css"))
	r := ctx.Request
	// Direct navigation also needs an initialized session for the upload form.
	if store := session.Current(r); store != nil {
		store.Set("workspace", true)
	}
	target, ceiling := "-14", "-1"
	var report, reference *mastercheck.Report
	var name, refName string
	var latestExport *exportView
	if s.backend != nil {
		if status, err := s.currentExport(r.Context()); err == nil {
			latestExport = &status
		}
	}
	var problem gosx.Node
	if r.Method == http.MethodPost {
		fail := func(status int, message string) {
			ctx.SetStatus(status)
			problem = toolStatus(message)
		}
		export := r.PostFormValue("analyze_export") == "latest"
		target, ceiling = r.PostFormValue("target_lufs"), r.PostFormValue("ceiling_dbtp")
		if len(target) > 32 || len(ceiling) > 32 {
			target, ceiling = "-14", "-1"
			fail(http.StatusUnprocessableEntity, "Enter a finite loudness target and peak ceiling.")
		} else {
			t, errT := strconv.ParseFloat(target, 64)
			c, errC := strconv.ParseFloat(ceiling, 64)
			switch {
			case r.ContentLength > masterCheckMaxRequestBytes:
				fail(http.StatusRequestEntityTooLarge, "Choose a stereo WAV up to 64 MiB.")
			case r.MultipartForm == nil:
				fail(http.StatusBadRequest, "Could not read the upload. Choose a stereo WAV up to 64 MiB.")
			case errT != nil || errC != nil || math.IsNaN(t) || math.IsInf(t, 0) || math.IsNaN(c) || math.IsInf(c, 0) || t < -120 || t > 0 || c < -120 || c > 0:
				fail(http.StatusUnprocessableEntity, "Enter a loudness target and peak ceiling between -120 and 0.")
			case len(r.MultipartForm.File["reference"]) > 1 || !export && len(r.MultipartForm.File["wav"]) != 1:
				fail(http.StatusUnprocessableEntity, "Choose a stereo WAV and at most one reference WAV.")
			default:
				var err error
				if export {
					var code int
					report, name, code, err = s.analyzeExport(r, latestExport, t, c)
					if err != nil {
						fail(code, err.Error())
					}
				} else {
					report, name, err = analyzeMasterUpload(r, "wav", t, c)
					if err != nil {
						fail(http.StatusUnprocessableEntity, err.Error())
					}
				}
				if err == nil && len(r.MultipartForm.File["reference"]) == 1 {
					reference, refName, err = analyzeMasterUpload(r, "reference", t, c)
					if err != nil {
						fail(http.StatusUnprocessableEntity, "Reference WAV rejected. "+err.Error())
					}
				}
			}
		}
	}
	form := gosx.El("form", gosx.Attrs(
		gosx.Attr("method", "post"), gosx.Attr("action", masterCheckPath),
		gosx.Attr("enctype", "multipart/form-data"), gosx.Attr("class", "master-check-form"),
		gosx.BoolAttr("data-gosx-native")),
		hidden("csrf_token", session.Token(r)),
		field("Stereo WAV", gosx.El("input", gosx.Attrs(gosx.Attr("type", "file"),
			gosx.Attr("name", "wav"), gosx.Attr("accept", ".wav,audio/wav,audio/x-wav"), gosx.BoolAttr("required")))),
		field("Reference WAV (optional)", gosx.El("input", gosx.Attrs(gosx.Attr("type", "file"), gosx.Attr("name", "reference"), gosx.Attr("accept", ".wav,audio/wav,audio/x-wav")))),
		field("Target loudness (LUFS)", numberInput("target_lufs", target, "-120", "0")),
		field("True peak ceiling (dBTP)", numberInput("ceiling_dbtp", ceiling, "-120", "0")),
		submit("", "", "Check master"))
	var results gosx.Node
	if report != nil {
		results = masterCheckResults(*report, name, reference, refName)
	}
	var latestForm gosx.Node
	if latestExport != nil {
		latestForm = masterCheckExportForm(r, *latestExport)
	}
	return studioToolPage("Master check", studioToolBack(r),
		gosx.El("div", gosx.Attrs(gosx.Attr("class", "master-check")),
			gosx.El("p", gosx.Text("Check your mix or compare it with a reference. Use stereo WAVs up to 64 MiB each at 44.1, 48 or 96 kHz. Studio leaves the files and session unchanged.")),
			problem, latestForm, form, results,
			gosx.El("a", gosx.Attrs(gosx.Attr("href", productionPath)), gosx.Text("Return to Sound desk"))))
}

func analyzeMasterUpload(r *http.Request, key string, target, ceiling float64) (*mastercheck.Report, string, error) {
	header := r.MultipartForm.File[key][0]
	if header.Size > masterCheckMaxFileBytes {
		return nil, "", fmt.Errorf("choose a stereo WAV up to 64 MiB")
	}
	file, err := header.Open()
	if err != nil {
		return nil, "", fmt.Errorf("could not open the uploaded WAV")
	}
	defer file.Close()
	result, err := mastercheck.Analyze(r.Context(), file, target, ceiling)
	if err != nil {
		return nil, "", err
	}
	return &result, header.Filename, nil
}

func (s *studioApp) analyzeExport(r *http.Request, status *exportView, target, ceiling float64) (*mastercheck.Report, string, int, error) {
	if status == nil {
		return nil, "", http.StatusBadGateway, fmt.Errorf("could not check the latest Studio export")
	}
	id := exportArtifactID(*status)
	switch {
	case id == "" || status.Revision == "" || status.SourceRevision == "" || status.CurrentSourceRevision == "" || !exportArtifactAvailable(*status):
		return nil, "", http.StatusNotFound, fmt.Errorf("there is no verifiable Studio export to analyze yet")
	case r.PostFormValue("artifact_id") != id || r.PostFormValue("artifact_revision") != status.Revision || r.PostFormValue("artifact_source_revision") != status.SourceRevision:
		return nil, "", http.StatusConflict, fmt.Errorf("the export changed. Refresh Master check and analyze the latest export again")
	case status.SourceRevision != status.CurrentSourceRevision:
		return nil, "", http.StatusConflict, fmt.Errorf("this export is from an earlier saved score. Render the latest score first")
	}
	data, code, err := s.exportAudioBytes(r.Context(), id)
	if err != nil {
		return nil, "", code, err
	}
	result, err := mastercheck.Analyze(r.Context(), bytes.NewReader(data), target, ceiling)
	if err != nil {
		return nil, "", http.StatusUnprocessableEntity, err
	}
	name := status.FileName
	if name == "" {
		name = "Studio export.wav"
	}
	return &result, name, http.StatusOK, nil
}

func masterCheckExportForm(r *http.Request, status exportView) gosx.Node {
	id := exportArtifactID(status)
	if id == "" || status.SourceRevision == "" {
		return gosx.Fragment()
	}
	stale := status.SourceRevision != status.CurrentSourceRevision
	message := "Analyze the latest completed Studio export. Optionally compare it with a reference WAV."
	if stale {
		message = "This export belongs to an earlier saved score. Render the latest score before analyzing it as current."
	} else if !exportArtifactAvailable(status) {
		message = "The latest Studio export is not ready to analyze."
	}
	button := gosx.El("button", gosx.Attrs(gosx.Attr("type", "submit"), gosx.Attr("disabled", stale || !exportArtifactAvailable(status))), gosx.Text("Analyze latest export"))
	return gosx.El("section", gosx.Attrs(gosx.Attr("class", "master-check-export")),
		gosx.El("h2", gosx.Text("Studio export")),
		gosx.El("p", gosx.Text(message)),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "master-file")), gosx.Text(id+" · score revision "+status.SourceRevision)),
		gosx.El("form", gosx.Attrs(gosx.Attr("method", "post"), gosx.Attr("action", masterCheckPath), gosx.Attr("enctype", "multipart/form-data"), gosx.Attr("class", "master-check-form"), gosx.BoolAttr("data-gosx-native")),
			hidden("csrf_token", session.Token(r)),
			hidden("analyze_export", "latest"),
			hidden("artifact_id", id),
			hidden("artifact_revision", status.Revision),
			hidden("artifact_source_revision", status.SourceRevision),
			field("Reference WAV (optional)", gosx.El("input", gosx.Attrs(gosx.Attr("type", "file"), gosx.Attr("name", "reference"), gosx.Attr("accept", ".wav,audio/wav,audio/x-wav")))),
			field("Target loudness (LUFS)", numberInput("target_lufs", "-14", "-120", "0")),
			field("True peak ceiling (dBTP)", numberInput("ceiling_dbtp", "-1", "-120", "0")),
			button))
}

func masterCheckNumber(v *float64, unit string) string {
	if v == nil {
		return "Unavailable"
	}
	return fmt.Sprintf("%.2f %s", *v, unit)
}

func masterCheckResults(r mastercheck.Report, name string, ref *mastercheck.Report, refName string) gosx.Node {
	metric := func(label, value string) gosx.Node {
		return gosx.Fragment(gosx.El("dt", gosx.Text(label)), gosx.El("dd", gosx.Text(value)))
	}
	reachable := "Unavailable"
	if r.TargetReachable != nil {
		if *r.TargetReachable {
			reachable = "Yes"
		} else {
			reachable = "No"
		}
	}
	lra := masterCheckNumber(r.LoudnessRangeLU, "LU")
	if r.LoudnessRangeLU != nil && !r.LRAStable {
		lra += " (short clip)"
	}
	metrics := gosx.El("dl", gosx.Attrs(gosx.Attr("class", "master-check-metrics")),
		metric("Integrated loudness", masterCheckNumber(r.IntegratedLUFS, "LUFS")),
		metric("True peak", masterCheckNumber(r.TruePeakDBTP, "dBTP")),
		metric("Sample peak", masterCheckNumber(r.SamplePeakDBFS, "dBFS")),
		metric("Loudness range", lra),
		metric("RMS level", masterCheckNumber(r.RMSDBFS, "dBFS")),
		metric("Crest factor", masterCheckNumber(r.CrestFactorDB, "dB")),
		metric("Peak to loudness ratio", masterCheckNumber(r.PLRDB, "dB")),
		metric("Headroom to 0 dBTP", masterCheckNumber(r.HeadroomDB, "dB")),
		metric("Margin to ceiling", masterCheckNumber(r.CeilingMarginDB, "dB")),
		metric("Phase correlation", masterCheckNumber(r.PhaseCorrelation, "")),
		metric("Mid RMS", masterCheckNumber(r.MidRMSDBFS, "dBFS")),
		metric("Side RMS", masterCheckNumber(r.SideRMSDBFS, "dBFS")),
		metric("Side to mid", masterCheckNumber(r.SideToMidDB, "dB")),
		metric("Mono loss", masterCheckNumber(r.MonoLossDB, "dB")),
		metric("Full-scale samples", strconv.FormatInt(r.ClippedSamples, 10)),
		metric("Requested gain", masterCheckNumber(r.RequestedGainDB, "dB")),
		metric("Safe static gain", masterCheckNumber(r.SafeGainDB, "dB")),
		metric("Target reachable with static gain", reachable))
	var warnings []gosx.Node
	for _, w := range r.Warnings {
		warnings = append(warnings, gosx.El("li", gosx.Text(w.Message)))
	}
	var warningList gosx.Node
	if len(warnings) > 0 {
		warningList = gosx.El("section", gosx.Attrs(gosx.Attr("class", "master-check-warnings")),
			gosx.El("h3", gosx.Text("Check these findings")), gosx.El("ul", gosx.Fragment(warnings...)))
	}
	var sections []gosx.Node
	for _, part := range r.Sections {
		// The meter shows RMS on a fixed -60 to 0 dBFS scale.
		level := 0.0
		if part.RMSDBFS != nil {
			level = max(0, min(60, *part.RMSDBFS+60))
		}
		label := fmt.Sprintf("%.1f to %.1f s", part.StartSeconds, part.EndSeconds)
		sections = append(sections, gosx.El("li", gosx.Attrs(gosx.Attr("class", "master-check-section")),
			gosx.El("span", gosx.Text(label)),
			gosx.El("meter", gosx.Attrs(gosx.Attr("min", "0"), gosx.Attr("max", "60"),
				gosx.Attr("value", strconv.FormatFloat(level, 'f', 2, 64)), gosx.Attr("aria-label", "RMS level "+label))),
			gosx.El("span", gosx.Text("RMS "+masterCheckNumber(part.RMSDBFS, "dBFS"))),
			gosx.El("span", gosx.Text("Peak "+masterCheckNumber(part.SamplePeakDBFS, "dBFS"))),
			gosx.El("span", gosx.Text("Mono loss "+masterCheckNumber(part.MonoLossDB, "dB")))))
	}
	return gosx.El("section", gosx.Attrs(gosx.Attr("class", "master-check-results")),
		gosx.El("h2", gosx.Text("Master analysis")),
		gosx.El("p", gosx.Attrs(gosx.Attr("class", "master-file")), gosx.Text(masterFilename(name, r))),
		warningList, masterComparison(r, ref, refName), masterBandView(r, ref), gosx.El("h3", gosx.Text("Mix measurements")), metrics,
		gosx.El("p", gosx.Text("Gain is an estimate. Measure the delivered file again after changing gain or processing.")),
		gosx.El("h3", gosx.Text("Level over time")),
		gosx.El("p", gosx.Text("Bars show RMS from -60 to 0 dBFS. Peaks in this view are sample peaks.")),
		gosx.El("ol", gosx.Attrs(gosx.Attr("class", "master-check-sections")), gosx.Fragment(sections...)))
}

func masterFilename(name string, r mastercheck.Report) string {
	return fmt.Sprintf("%s · %d Hz · %d-bit %s · %.1f seconds", name, r.SampleRate, r.BitDepth, r.Encoding, r.DurationSeconds)
}

func masterComparison(mix mastercheck.Report, ref *mastercheck.Report, refName string) gosx.Node {
	if ref == nil {
		return gosx.Fragment()
	}
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	c := mastercheck.Compare(mix, *ref)
	row := func(label, unit string, x, y, d *float64) gosx.Node {
		delta := "—"
		if d != nil {
			delta = fmt.Sprintf("%+.2f", *d)
		}
		return el("tr", el("th", as(a("scope", "row")), txt(label+" · "+unit)), el("td", txt(masterValue(x))), el("td", txt(masterValue(y))), el("td", txt(delta)))
	}
	trim := "Loudness matching is unavailable for one or both files."
	if c.MatchedLUFS != nil {
		trim = fmt.Sprintf("To compare at %.1f LUFS, trim the mix by %+.1f dB and the reference by %+.1f dB. These are monitoring gains only.", *c.MatchedLUFS, c.TrimADB, c.TrimBDB)
	}
	return el("section", as(a("class", "master-reference")),
		el("h3", txt("Reference comparison")),
		el("p", as(a("class", "master-file")), txt(masterFilename(refName, *ref))),
		el("table", el("thead", el("tr", el("th", txt("Measurement")), el("th", txt("Mix")), el("th", txt("Reference")), el("th", txt("Mix − ref")))),
			el("tbody", row("Loudness", "LUFS", mix.IntegratedLUFS, ref.IntegratedLUFS, c.IntegratedLU),
				row("True peak", "dBTP", mix.TruePeakDBTP, ref.TruePeakDBTP, c.TruePeakDB),
				row("Peak to loudness", "dB", mix.PLRDB, ref.PLRDB, c.PLRDB),
				row("Loudness range", "LU", mix.LoudnessRangeLU, ref.LoudnessRangeLU, c.LoudnessRangeLU),
				row("Mono loss", "dB", mix.MonoLossDB, ref.MonoLossDB, c.MonoLossDB))),
		el("p", txt(trim)), el("small", txt("A dash means there was too little signal or time for a reliable comparison.")))
}

func masterValue(v *float64) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("%.2f", *v)
}

func masterBandView(mix mastercheck.Report, ref *mastercheck.Report) gosx.Node {
	a, as, el, txt := gosx.Attr, gosx.Attrs, gosx.El, gosx.Text
	bandLine := func(source, band string, b mastercheck.Band) gosx.Node {
		percent, loss, label := 0.0, "—", "—"
		if b.SharePercent != nil {
			percent = *b.SharePercent
			label = fmt.Sprintf("%.1f%%", percent)
		}
		if b.MonoLossDB != nil && percent >= .01 {
			loss = fmt.Sprintf("%.1f dB", *b.MonoLossDB)
		}
		style := "master-band-line"
		if source == "Ref" {
			style += " is-reference"
		}
		if b.MonoLossDB != nil && *b.MonoLossDB > 6 && percent >= 1 {
			style += " has-loss"
		}
		return el("div", as(a("class", style)), el("span", txt(source)),
			el("meter", as(a("min", "0"), a("max", "100"), a("value", strconv.FormatFloat(percent, 'f', 4, 64)), a("aria-label", source+" "+band+" energy share"))),
			el("span", txt(label)), el("span", txt(loss)))
	}
	var rows []gosx.Node
	for i, b := range mix.Bands {
		label := fmt.Sprintf("%d–%d Hz", b.LowHz, b.HighHz)
		var other gosx.Node
		if ref != nil && i < len(ref.Bands) {
			r := ref.Bands[i]
			if r.HighHz != b.HighHz {
				label = fmt.Sprintf("%d Hz and up", b.LowHz)
			}
			other = bandLine("Ref", label, r)
		}
		rows = append(rows, el("li", el("strong", txt(label)), el("div", bandLine("Mix", label, b), other)))
	}
	return el("section", as(a("class", "master-balance")),
		el("h3", txt("Tonal balance and mono loss")),
		el("p", txt("Bars show the share of stereo energy in each range. The last column shows how much level disappears in mono. Very quiet bands show a dash.")),
		el("div", as(a("class", "master-band-head")), el("span", txt("Frequency")), el("span", txt("Share")), el("span", txt("Mono loss"))),
		el("ul", gosx.Fragment(rows...)))
}
