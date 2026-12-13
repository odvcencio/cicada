package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"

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
