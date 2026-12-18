package main

import (
	"io"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"m31labs.dev/cicada/internal/production"
)

func TestSoundDeskControls(t *testing.T) {
	originals := append([]production.Note(nil), production.Presets[0].Notes...)
	p, err := deskPatch(url.Values{"preset": {"redline"}, "phrase": {"glass-taxi"}, "chain": {"dry"}, "motion": {"0.9"}})
	if err != nil || p.Instrument != "flash" || p.Chain != "dry" || p.Motion != .9 || p.Notes[0].MIDI != 64 || !reflect.DeepEqual(originals, production.Presets[0].Notes) {
		t.Fatalf("mono adaptation changed the phrase or ignored settings: %+v, %v", p, err)
	}
	for _, raw := range []string{"colour=NaN", "pan=-2", "preset=unknown", "phrase=unknown", "attack=4.6", "chain=invalid", "delay=-100", "release=0"} {
		q, _ := url.ParseQuery(raw)
		if _, err := deskPatch(q); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestSoundDeskDownloads(t *testing.T) {
	address, client, writes := testApp(t)
	page := getPage(t, client, address+productionPath+"?preset=side-street&colour=0.29")
	for _, want := range []string{"Side Street", "colour = 0.29", "Save project", masterCheckPath, "desk-roll"} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, pair := range []struct {
		format, prefix string
		status         int
	}{{"wav", "RIFF", 200}, {"zip", "PK", 200}, {"unknown", "", 400}, {"wav&attack=0", "", 422}} {
		resp, err := client.Get(address + productionMediaPath + "?preset=last-stop&format=" + pair.format)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != pair.status || !strings.HasPrefix(string(data), pair.prefix) {
			t.Fatalf("download %s: %d, %v", pair.format, resp.StatusCode, err)
		}
		if pair.format == "zip" && !strings.Contains(resp.Header.Get("Content-Disposition"), "last-stop.zip") {
			t.Fatal("missing attachment name")
		}
	}
	if len(*writes) != 0 {
		t.Fatal("desk changed the open score")
	}
}

func TestSoundDeskAdaptsUploadedNotesWithoutMutation(t *testing.T) {
	p := production.Presets[0]
	p.Notes = []production.Note{{Step: 5, Length: 9, MIDI: 40, Velocity: 70}, {Step: 0, Length: 8, MIDI: 45, Velocity: 90}, {Step: 0, Length: 8, MIDI: 50, Velocity: 80}}
	original := append([]production.Note(nil), p.Notes...)
	q := url.Values{"instrument": {"flash"}, "patch": {"receipt"}, "phrase": {"imported"}}
	got, err := deskControls(p, q)
	if err != nil || len(got.Notes) != 2 || got.Notes[0].MIDI != 50 || got.Notes[0].Length != 5 || got.Notes[1].MIDI != 40 || !reflect.DeepEqual(p.Notes, original) {
		t.Fatalf("wrong top line or mutated original: %+v %v", got.Notes, err)
	}
}

func TestSoundDeskRedirectOnlyCarriesControls(t *testing.T) {
	q := url.Values{"csrf_token": {"private"}, "revision": {"rev"}, "source_revision": {"src"}, "generation": {"20"}, "review": {"id"}, "accept": {"yes"}, "action": {"apply"}, "colour": {"0.8"}}
	if got := deskValues(q).Encode(); got != "colour=0.8" {
		t.Fatal(got)
	}
}
