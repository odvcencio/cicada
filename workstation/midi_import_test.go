package main

import (
	"bytes"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/smf"
)

func TestMIDIImportPreviewDownloadAndStaleReplacement(t *testing.T) {
	address, client, writes := testApp(t)
	back := "/studio?dock=clip&pattern=old&tab=mixer"
	page := getPage(t, client, address+midiImportPath+"?"+url.Values{"back": {back}}.Encode())
	token := tokenFromPage(t, page)
	file := smf.File{PPQ: 960, Tracks: []smf.TrackChunk{{Name: "Flute", Notes: []smf.Note{{Note: 72, Dur: 240, Vel: 90}}}}}
	source, _, err := smf.ImportSource(file, smf.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	form := multipart.NewWriter(&data)
	for k, v := range map[string]string{"csrf_token": token, "back": back, "revision": "current", "source_revision": "current-sources", "generation": "0"} {
		if err := form.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreateFormFile("midi", "Flute.mid")
	if err != nil {
		t.Fatal(err)
	}
	if err := smf.Encode(file, part); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, address+midiImportPath, &data)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", address)
	req.Header.Set("Content-Type", form.FormDataContentType())
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "MIDI import preview") || !strings.Contains(string(body), "Cross-bar retriggers") || len(*writes) != 0 {
		t.Fatalf("preview: %d %v, writes %d", response.StatusCode, err, len(*writes))
	}
	values := url.Values{"csrf_token": {tokenFromPage(t, string(body))}, "revision": {"current"}, "source_revision": {"current-sources"}, "generation": {"0"}, "intent": {"replace"}, "back": {back}, "filename": {"Flute.mid"}, "source": {strings.ReplaceAll(string(source), "\n", "\r\n")}}
	download := post(t, client, address+midiImportPath+"/download", values, false, address)
	downloaded, err := io.ReadAll(download.Body)
	if err != nil || download.StatusCode != http.StatusOK || !bytes.Equal(downloaded, source) || !strings.Contains(download.Header.Get("Content-Disposition"), "Flute.cicada") || len(*writes) != 0 {
		t.Fatalf("download: %d %v, writes %d", download.StatusCode, err, len(*writes))
	}
	values.Set("source_revision", "older-project-sources")
	if refused := post(t, client, address+midiImportPath, values, false, address); refused.StatusCode != http.StatusConflict || len(*writes) != 0 {
		t.Fatalf("stale preview: status %d, writes %d", refused.StatusCode, len(*writes))
	}
	values.Set("source_revision", "current-sources")
	applied := post(t, client, address+midiImportPath, values, false, address)
	if applied.StatusCode != http.StatusSeeOther || applied.Header.Get("Location") != "/studio?dock=clip&tab=mixer" || len(*writes) != 1 ||
		(*writes)[0]["source"] != string(source) || (*writes)[0]["source_revision"] != "current-sources" {
		t.Fatalf("apply: %d, location %q, writes %v", applied.StatusCode, applied.Header.Get("Location"), *writes)
	}
}

func postMIDIImport(t *testing.T, client *http.Client, address, token string, fields map[string]string, data []byte, filename string) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	base := map[string]string{"csrf_token": token, "back": "/studio", "revision": "current", "source_revision": "current-sources", "generation": "0"}
	for k, v := range fields {
		base[k] = v
	}
	for k, v := range base {
		if err := form.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreateFormFile("midi", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, address+midiImportPath, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", address)
	req.Header.Set("Content-Type", form.FormDataContentType())
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(body)
}

func encodeMIDI(t *testing.T, file smf.File) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := smf.Encode(file, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func midiCheckboxChecked(t *testing.T, page, name string) bool {
	t.Helper()
	i := strings.Index(page, `name="`+name+`"`)
	if i < 0 {
		t.Fatalf("checkbox %q missing", name)
	}
	rest := page[i:]
	end := strings.Index(rest, ">")
	if end < 0 {
		t.Fatalf("checkbox %q tag unterminated", name)
	}
	return strings.Contains(rest[:end], "checked")
}

func previewSource(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `name="source"`)
	if i < 0 {
		t.Fatal("generated score textarea missing")
	}
	rest := page[i:]
	start := strings.Index(rest, ">")
	if start < 0 {
		t.Fatal("generated score textarea unterminated")
	}
	rest = rest[start+1:]
	end := strings.Index(rest, "</textarea>")
	if end < 0 {
		t.Fatal("generated score textarea not closed")
	}
	return html.UnescapeString(rest[:end])
}

func assertNoScriptOrCLIFlags(t *testing.T, body string) {
	t.Helper()
	if start := strings.Index(body, `<main class="score-tool">`); start >= 0 {
		section := body[start:]
		if end := strings.Index(section, "</main>"); end >= 0 {
			section = section[:end]
		}
		if strings.Contains(section, "<script") {
			t.Fatal("tool main section contains inline <script")
		}
	}
	for _, leaked := range []string{"--drop-controllers", "--snap-tempo", "--timing", "--quantize"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("page leaks %q", leaked)
		}
	}
}

func TestMIDIImportPageShowsPlayedTimingAndOptions(t *testing.T) {
	address, client, _ := testApp(t)
	page := getPage(t, client, address+midiImportPath)
	for _, want := range []string{
		"Played timing (keep gestures)", "Exact onsets", "1/64", "1/32t",
		"Snap mid-bar tempo changes to bar lines", "Drop unsupported controllers and program changes",
		`name="snap_tempo"`, `name="drop_controllers"`,
		"Choose a type 0 or 1 MIDI file to preview it as an editable score. Played timing preserves MPE, bends, pressure, sustain and microtiming.",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("GET import page missing %q", want)
		}
	}
	if strings.Contains(page, "fixed-tempo 4/4") {
		t.Fatal("GET import page still mentions fixed-tempo 4/4")
	}
	assertNoScriptOrCLIFlags(t, page)
	if midiCheckboxChecked(t, page, "snap_tempo") || midiCheckboxChecked(t, page, "drop_controllers") {
		t.Fatal("GET import page checkboxes should start unchecked")
	}
}

func expressiveMIDIFile() smf.File {
	return smf.File{
		Format: 1,
		PPQ:    960,
		Tracks: []smf.TrackChunk{{
			Name:    "Lead",
			EndTick: 3840,
			Notes: []smf.Note{
				{Tick: 0, Dur: 480, Note: 60, Vel: 100, Chan: 0},
				{Tick: 480, Dur: 480, Note: 64, Vel: 100, Chan: 0},
			},
			Events: []smf.ChannelEvent{
				{Tick: 120, Status: 0xa0, Data1: 60, Data2: 96},
				{Tick: 600, Status: 0xa0, Data1: 64, Data2: 112},
			},
		}},
	}
}

func TestMIDIImportPlayedTimingPreservesGestures(t *testing.T) {
	address, client, writes := testApp(t)
	token := tokenFromPage(t, getPage(t, client, address+midiImportPath))
	status, body := postMIDIImport(t, client, address, token, map[string]string{"grid": "Played timing (keep gestures)"}, encodeMIDI(t, expressiveMIDIFile()), "Lead.mid")
	if status != http.StatusOK {
		t.Fatalf("played import: %d %s", status, body)
	}
	assertNoScriptOrCLIFlags(t, body)
	for _, want := range []string{"MIDI import preview", "Gestures preserved", "Cross-bar retriggers", "Played timing preserves MPE"} {
		if !strings.Contains(body, want) {
			t.Fatalf("played import preview missing %q", want)
		}
	}
	if len(*writes) != 0 {
		t.Fatalf("preview wrote %d edits", len(*writes))
	}
	source := previewSource(t, body)
	if !strings.Contains(source, "gesture") && !strings.Contains(source, "bend") && !strings.Contains(source, "pressure") {
		t.Fatalf("played import source has no expression:\n%s", source)
	}
	score, ds := notation.Parse([]byte(source))
	if score == nil {
		t.Fatalf("played import source did not parse: %v\n%s", ds, source)
	}
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("played import source has parse error %+v:\n%s", d, source)
		}
	}
}

func defectiveMIDI() []byte {
	events := []byte{0x00, 0x80, 60, 0, 0x00, 0x90, 62, 100, 0x60, 0x80, 62, 0, 0x00, 0xff, 0x2f, 0x00}
	out := []byte("MThd\x00\x00\x00\x06\x00\x00\x00\x01\x03\xc0MTrk")
	n := len(events)
	out = append(out, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	return append(out, events...)
}

func TestMIDIImportDecodeCountedRepairs(t *testing.T) {
	address, client, _ := testApp(t)
	token := tokenFromPage(t, getPage(t, client, address+midiImportPath))
	// No grid field: the POST default keeps the existing Exact onsets behaviour.
	status, body := postMIDIImport(t, client, address, token, nil, defectiveMIDI(), "Defective.mid")
	if status != http.StatusOK {
		t.Fatalf("defective import: %d %s", status, body)
	}
	assertNoScriptOrCLIFlags(t, body)
	if !strings.Contains(body, "Decoder repairs") || !strings.Contains(body, "stray note-off") {
		t.Fatalf("defective import preview missing decoder repairs:\n%s", body)
	}
}

func tempoControllerMIDIFile() smf.File {
	tempo := func(bpm float64) []byte {
		micros := uint32(60e6/bpm + 0.5)
		return []byte{byte(micros >> 16), byte(micros >> 8), byte(micros)}
	}
	return smf.File{
		Format:      1,
		PPQ:         960,
		TempoMicros: 500000,
		Tracks: []smf.TrackChunk{
			{Name: "tempo", EndTick: 3840 * 4, Meta: []smf.MetaEvent{
				{Tick: 0, Type: 0x51, Data: tempo(120)},
				{Tick: 3840 + 900, Type: 0x51, Data: tempo(90)},
			}},
			{Name: "lead", EndTick: 3840 * 4, Notes: []smf.Note{
				{Note: 60, Vel: 100, Dur: 480},
				{Tick: 3840 * 3, Note: 62, Vel: 100, Dur: 480},
			}, Events: []smf.ChannelEvent{
				{Tick: 0, Status: 0xb0, Data1: 7, Data2: 100},
				{Tick: 0, Status: 0xc0, Data1: 5},
			}},
		},
	}
}

func TestMIDIImportGridSnapTempoAndDropControllers(t *testing.T) {
	address, client, writes := testApp(t)
	token := tokenFromPage(t, getPage(t, client, address+midiImportPath))
	data := encodeMIDI(t, tempoControllerMIDIFile())
	// Refused without the checkboxes, with checked state preserved and no CLI flags.
	status, body := postMIDIImport(t, client, address, token, map[string]string{"grid": "1/16", "snap_tempo": "on"}, data, "Tempo.mid")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("refused import: %d %s", status, body)
	}
	assertNoScriptOrCLIFlags(t, body)
	if !midiCheckboxChecked(t, body, "snap_tempo") || midiCheckboxChecked(t, body, "drop_controllers") {
		t.Fatal("refused import did not preserve checkbox state")
	}
	if !strings.Contains(body, "Drop unsupported controllers") && !strings.Contains(body, "Snap mid-bar tempo") {
		t.Fatalf("refused import lacks Studio guidance:\n%s", body)
	}
	// Expressive events in grid mode are refused without leaking CLI flags either.
	status, body = postMIDIImport(t, client, address, token, map[string]string{"grid": "Exact onsets"}, encodeMIDI(t, expressiveMIDIFile()), "Lead.mid")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("expressive grid import: %d %s", status, body)
	}
	assertNoScriptOrCLIFlags(t, body)
	if !strings.Contains(body, "Played timing (keep gestures)") {
		t.Fatalf("expressive refusal lacks played-timing guidance:\n%s", body)
	}
	// With both checkboxes the same tempo/controller file previews in grid mode.
	status, body = postMIDIImport(t, client, address, token, map[string]string{"grid": "1/16", "snap_tempo": "on", "drop_controllers": "on"}, data, "Tempo.mid")
	if status != http.StatusOK {
		t.Fatalf("snapped/dropped import: %d %s", status, body)
	}
	assertNoScriptOrCLIFlags(t, body)
	for _, want := range []string{"MIDI import preview", "Tempo changes", "Snapped tempos", "Dropped events", "Cross-bar retriggers"} {
		if !strings.Contains(body, want) {
			t.Fatalf("snapped/dropped preview missing %q", want)
		}
	}
	if len(*writes) != 0 {
		t.Fatalf("preview wrote %d edits", len(*writes))
	}
}
