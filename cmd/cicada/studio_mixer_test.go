package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
)

const studioMixerScore = `cicada 2

title "Mixer"

tempo 120

key a minor

fx room delay {
  feedback = 0.35
}

fx space reverb {}

fx grit drive {}

fx edge drive {}

fx glue comp {}

bus music {
  insert = glue
}

bus sfx {}

master {
  level = -1dB
  mute = off
  solo = off
  insert = none
}

track bass acid {
  // stored level
  level = -6dB
  mute = off
  insert = grit
  send room = 0.25
  out = music
}

pattern pulse acid {
  1 . 5 .
}

scene main {
  bass = pulse
}

song {
  main
}
`

var studioMixerEdition1Score = ""

func TestStudioMixerTapeSend(t *testing.T) {
	source := strings.Replace(studioMixerScore, "fx room delay {", "fx room tape {", 1)
	source = strings.Replace(source, "send room = 0.25", "send room = -3dB", 1)
	handler, _ := studioMixerTestHandler(t, source)
	response := studioCall(t, handler, "/api/mixer", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("mixer view: %d %s", response.Code, response.Body.String())
	}
	var view studioMixerView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Tracks) != 1 || len(view.Tracks[0].Sends) != 1 {
		t.Fatalf("missing tape send: %+v", view.Tracks)
	}
	send := view.Tracks[0].Sends[0]
	if send.To != "room" || send.Kind != "tape" || send.Level != "-3dB" || send.Address != "bass.send.delay" || !send.Supported {
		t.Fatalf("tape send: %+v", send)
	}
	if len(view.Returns) != 2 || view.Returns[0].Kind != "tape" || view.Returns[0].Meter != "a" {
		t.Fatalf("tape return: %+v", view.Returns)
	}
}

func TestStudioMixerViewAndRoutes(t *testing.T) {
	handler, path := studioMixerTestHandler(t, studioMixerScore)
	response := studioCall(t, handler, "/api/mixer", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"tracks"`) || !strings.Contains(response.Body.String(), `"addresses"`) {
		t.Fatalf("mixer view: %d %s", response.Code, response.Body.String())
	}
	var view studioMixerView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Tracks) != 1 || len(view.Returns) != 2 || len(view.Buses) != 2 || view.Master.ID != "master" {
		t.Fatalf("mixer view projection: tracks=%d buses=%d returns=%d master=%s", len(view.Tracks), len(view.Buses), len(view.Returns), view.Master.ID)
	}
	if view.Returns[0].Meter != "a" || view.Returns[1].Meter != "b" {
		t.Fatalf("effect return meter mapping: delay=%q reverb=%q", view.Returns[0].Meter, view.Returns[1].Meter)
	}
	if view.Tracks[0].Fields["level"].Address != "bass.level" || view.Tracks[0].Fields["level"].SourceRange.Start == 0 {
		t.Fatalf("track parameter address/range missing: %+v", view.Tracks[0].Fields["level"])
	}
	if view.Tracks[0].Sends[0].Address != "bass.send.delay" || view.Master.Fields["level"].Address != "master.level" || view.Tempo != 120 {
		t.Fatalf("parameter API mapping: send=%+v master=%+v tempo=%g", view.Tracks[0].Sends[0], view.Master.Fields["level"], view.Tempo)
	}

	revision := studioRevision([]byte(studioMixerScore))
	invalid := studioCall(t, handler, "/api/mixer", map[string]any{"revision": revision, "path": "bass.pan", "value": 2})
	if invalid.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid mixer edit: %d %s", invalid.Code, invalid.Body.String())
	}
	unsupported := studioCall(t, handler, "/api/mixer", map[string]any{"revision": revision, "path": "music.pan", "value": .4})
	if unsupported.Code != http.StatusUnprocessableEntity || !strings.Contains(unsupported.Body.String(), "CICADA-UNSUPPORTED") {
		t.Fatalf("unsupported bus pan: %d %s", unsupported.Code, unsupported.Body.String())
	}
	stale := studioCall(t, handler, "/api/mixer", map[string]any{"revision": strings.Repeat("0", 64), "path": "bass.level", "value": -3.5})
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale mixer revision: %d %s", stale.Code, stale.Body.String())
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != studioMixerScore {
		t.Fatalf("rejected edits changed the score: %v", err)
	}
	accepted := studioCall(t, handler, "/api/mixer", map[string]any{"revision": revision, "path": "bass.level", "value": -3.47})
	if accepted.Code != http.StatusOK || !strings.Contains(accepted.Body.String(), `"changedRange"`) {
		t.Fatalf("valid mixer edit: %d %s", accepted.Code, accepted.Body.String())
	}
	content, err = os.ReadFile(path)
	if err != nil || !strings.Contains(string(content), "// stored level\n  level = -3.5dB") {
		t.Fatalf("source was not saved after mixer edit: %v\n%s", err, content)
	}
	off := studioCall(t, handler, "/api/mixer", map[string]any{"revision": studioRevision(content), "path": "bass.level", "value": "off"})
	if off.Code != http.StatusOK {
		t.Fatalf("saved track level off: %d %s", off.Code, off.Body.String())
	}
	content, err = os.ReadFile(path)
	if err != nil || !strings.Contains(string(content), "level = -3.5dB") || !strings.Contains(string(content), "mute = on") {
		t.Fatalf("track level off did not persist mute: %v\n%s", err, content)
	}
	restored := studioCall(t, handler, "/api/mixer", map[string]any{"revision": studioRevision(content), "path": "bass.level", "value": -2.3})
	if restored.Code != http.StatusOK {
		t.Fatalf("restored track level: %d %s", restored.Code, restored.Body.String())
	}
	content, err = os.ReadFile(path)
	if err != nil || !strings.Contains(string(content), "level = -2.3dB") || strings.Contains(string(content), "mute = on") {
		t.Fatalf("moving the fader from Off must save the level and clear the mute: %v\n%s", err, content)
	}
	history := studioCall(t, handler, "/api/history", nil)
	if !strings.Contains(history.Body.String(), "Mix: bass level -6 dB to -3.5 dB") {
		t.Fatalf("mixer gesture history entry missing: %s", history.Body.String())
	}
	if count := strings.Count(history.Body.String(), "Mix: bass level -6 dB to -3.5 dB"); count != 1 {
		t.Fatalf("expected one history entry for the gesture, got %d: %s", count, history.Body.String())
	}
}

func TestStudioMixerEditionOneUpgradeRequiresConfirmation(t *testing.T) {
	legacy, err := os.ReadFile(filepath.Join("..", "..", "examples", "fx", "delay-send.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	studioMixerEdition1Score = string(legacy)
	handler, path := studioMixerTestHandler(t, studioMixerEdition1Score)
	revision := studioRevision([]byte(studioMixerEdition1Score))
	first := studioCall(t, handler, "/api/mixer", map[string]any{"revision": revision, "path": "bass.level", "value": -3.5})
	if first.Code != http.StatusConflict || !strings.Contains(first.Body.String(), "This score uses edition 1. Upgrade to edition 2 to save mixer changes?") {
		t.Fatalf("edition-1 prompt: %d %s", first.Code, first.Body.String())
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != studioMixerEdition1Score {
		t.Fatalf("unconfirmed migration changed source: %v", err)
	}
	confirmed := studioCall(t, handler, "/api/mixer", map[string]any{"revision": revision, "path": "bass.level", "value": -3.5, "confirmUpgrade": true})
	if confirmed.Code != http.StatusOK {
		t.Fatalf("confirmed edition-1 mixer edit: %d %s", confirmed.Code, confirmed.Body.String())
	}
	content, err = os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(content), "cicada 2\n") || !strings.Contains(string(content), "send delay = 0.4") || !strings.Contains(string(content), "level = -3.5dB") {
		t.Fatalf("edition-1 migration did not use the fix path: %v\n%s", err, content)
	}
	document, err := notation.ParseDocument(content)
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := notation.Format(document)
	if err != nil || !bytes.Equal(formatted, content) {
		t.Fatalf("edition-1 upgrade is not formatter-clean: %v\nsource:\n%s\nformatted:\n%s", err, content, formatted)
	}
}

func studioMixerTestHandler(t *testing.T, source string) (http.Handler, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "score.cicada")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	handler, err := studioHandler(path)
	if err != nil {
		t.Fatal(err)
	}
	return handler, path
}

func TestStudioMixerResolvesPresetEffectKinds(t *testing.T) {
	source := []byte("cicada 2\npreset wet { instrument=builtin.delay feedback=0.3 }\nfx echo wet {}\ntrack lead acid { send echo=0.4 }\npattern melody { 1 . }\nscene main { lead=melody }\nsong { main }\n")
	filename := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(filename, source, 0600); err != nil {
		t.Fatal(err)
	}
	view, err := buildStudioMixerView(filename, source)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Tracks) != 1 || len(view.Tracks[0].Sends) != 1 || view.Tracks[0].Sends[0].Kind != "delay" || len(view.Returns) != 1 || view.Returns[0].Kind != "delay" {
		t.Fatalf("preset sends and returns missing: tracks=%d sends=%d returns=%d", len(view.Tracks), len(view.Tracks[0].Sends), len(view.Returns))
	}
	if view.Returns[0].SourceRange == (mixerLineRange{}) {
		t.Fatal("source range for preset instance lost")
	}
}

// A send to a later reverb (return slots C to H) has no live address yet:
// mix.send_b is the send to the first reverb. Its knob shows the level the
// source writes and previews nothing, and a track may send to two reverbs.
func TestStudioMixerLaterReverbSendHasNoLiveAddress(t *testing.T) {
	source := []byte("cicada 2\nfx hall reverb {}\nfx room reverb {}\ntrack keys acid { send room = -12dB }\ntrack pads acid { send hall = -6dB send room = -18dB pre }\npattern melody { 1 . }\nscene main { keys=melody pads=melody }\nsong { main }\n")
	filename := filepath.Join(t.TempDir(), "main.cicada")
	if err := os.WriteFile(filename, source, 0600); err != nil {
		t.Fatal(err)
	}
	view, err := buildStudioMixerView(filename, source)
	if err != nil {
		t.Fatal(err)
	}
	sends := map[string]mixerSendView{}
	for _, track := range view.Tracks {
		for _, send := range track.Sends {
			sends[send.Path] = send
		}
	}
	for path, want := range map[string]string{"keys.send.room": "-12dB", "pads.send.room": "-18dB"} {
		send, ok := sends[path]
		if !ok {
			t.Fatalf("no control for %s: %+v", path, sends)
		}
		if send.Address != "" || !send.Supported || fmt.Sprint(send.Value) != fmt.Sprint(mixerSendAddressValue(want)) {
			t.Fatalf("%s: address %q supported %v (%s) value %v, want no address and the source value %v", path, send.Address, send.Supported, send.Reason, send.Value, mixerSendAddressValue(want))
		}
	}
	hall := sends["pads.send.hall"]
	if hall.Address != "pads.send.reverb" || !hall.Supported {
		t.Fatalf("the send to the first reverb lost its live address: %+v", hall)
	}
}

func TestStudioMixerGroupBusesInlineFXAndTrackOutChoices(t *testing.T) {
	source := `cicada 2
tempo 120
key a minor

fx room reverb {}
fx bus_eq eq { type = highpass frequency = 80Hz q = 0.7 gain = 0dB }
fx inline_tape tape { feedback = 0.25 }
fx inline_rev reverb { mix = 0.2 }

bus music {}
bus sfx {}
bus drums {
  level = -2dB
  pan = -0.2
  out = master
  insert = bus_eq -> inline_rev
  send room = -12dB
}

track kick acid {
  out = drums
}
track bass acid {
  insert = inline_tape
  out = music
}

pattern p1 acid { 1 . 5 . }
scene main { kick = p1 bass = p1 }
song { main }
`
	handler, _ := studioMixerTestHandler(t, source)
	response := studioCall(t, handler, "/api/mixer", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("mixer view: %d %s", response.Code, response.Body.String())
	}
	var view studioMixerView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Tracks) != 2 || strings.Join(view.Tracks[0].Fields["out"].Choices, ",") != "music,sfx,drums" {
		t.Fatalf("track out choices = %v", view.Tracks[0].Fields["out"].Choices)
	}
	if !view.Tracks[1].InsertOK {
		t.Fatalf("track inline tape should have InsertOK=true, got %q", view.Tracks[1].InsertWhy)
	}
	if len(view.Buses) != 3 || view.Buses[2].ID != "drums" {
		t.Fatalf("expected 3 buses ending with drums, got %+v", view.Buses)
	}
	drums := view.Buses[2]
	if !drums.InsertOK || strings.Join(drums.Inserts, ",") != "bus_eq,inline_rev" {
		t.Fatalf("drums inserts = %v ok=%v (%s)", drums.Inserts, drums.InsertOK, drums.InsertWhy)
	}
	if strings.Join(drums.Fields["out"].Choices, ",") != "master,music" || drums.Fields["out"].Value != "master" {
		t.Fatalf("drums out = %+v", drums.Fields["out"])
	}
	if !drums.Fields["level"].Supported || drums.Fields["level"].Value != -2.0 || !drums.Fields["pan"].Supported || drums.Fields["pan"].Value != -0.2 {
		t.Fatalf("drums level/pan = %+v / %+v", drums.Fields["level"], drums.Fields["pan"])
	}
	if drums.Fields["mute"].Supported || drums.Fields["solo"].Supported {
		t.Fatalf("drums mute/solo should be unsupported: %+v / %+v", drums.Fields["mute"], drums.Fields["solo"])
	}
	if len(drums.Sends) != 1 || drums.Sends[0].Path != "drums.send.room" || !drums.Sends[0].Supported {
		t.Fatalf("drums sends = %+v", drums.Sends)
	}
	// view.Returns keeps strictly send returns (only room), never inline_tape or inline_rev.
	if len(view.Returns) != 1 || view.Returns[0].Name != "room" || view.Returns[0].Meter != "b" {
		t.Fatalf("view.Returns leaked inline inserts: %+v", view.Returns)
	}
	effectFields := map[string]int{}
	for _, fx := range view.Effects {
		effectFields[fx.Name] = len(fx.Fields)
	}
	if effectFields["bus_eq"] == 0 || effectFields["inline_tape"] == 0 || effectFields["inline_rev"] == 0 {
		t.Fatalf("group bus / inline insert effect fields missing: %+v", effectFields)
	}
}

func TestStudioMixerCompSidechainChoicesAndWrites(t *testing.T) {
	source := `cicada 2
tempo 120
key a minor

fx duck comp {}
fx bus_glue comp {}
fx master_glue comp {}

bus music {
  insert = master_glue
}
bus sfx {}
bus drums {
  out = master
  insert = bus_glue
}

track kick acid {}
track bass acid {
  insert = duck
}

pattern p1 acid { 1 . 5 . }
scene main { kick = p1 bass = p1 }
song { main }
`
	handler, path := studioMixerTestHandler(t, source)
	response := studioCall(t, handler, "/api/mixer", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("mixer view: %d %s", response.Code, response.Body.String())
	}
	var view studioMixerView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	sidechains := map[string]mixerField{}
	for _, fx := range view.Effects {
		for _, f := range fx.Fields {
			if f.Descriptor.ID == "fx.comp.sidechain" {
				sidechains[fx.Name] = f
			}
		}
	}
	if got := strings.Join(sidechains["duck"].Choices, ","); got != "none,kick" || sidechains["duck"].Value != "none" {
		t.Fatalf("track comp sidechain = %+v", sidechains["duck"])
	}
	if got := strings.Join(sidechains["bus_glue"].Choices, ","); got != "none,kick,bass" || sidechains["bus_glue"].Value != "none" {
		t.Fatalf("group bus comp sidechain = %+v", sidechains["bus_glue"])
	}
	if got := strings.Join(sidechains["master_glue"].Choices, ","); got != "none,kick,bass,music,sfx" || sidechains["master_glue"].Value != "music" {
		t.Fatalf("music bus comp sidechain = %+v", sidechains["master_glue"])
	}

	// Set track comp sidechain to kick, then clear with "none".
	reply := mixerRoute(t, path, studioEdit{Path: "duck.sidechain", Value: json.RawMessage(`"kick"`)})
	if reply.Code != http.StatusOK || !bytes.Contains(reply.Score, []byte("sidechain = kick")) {
		t.Fatalf("set duck.sidechain = kick: %d %+v\n%s", reply.Code, reply.Body, reply.Score)
	}
	cleared := mixerRoute(t, path, studioEdit{Path: "duck.sidechain", Value: json.RawMessage(`"none"`)})
	if cleared.Code != http.StatusOK || bytes.Contains(cleared.Score, []byte("sidechain = kick")) {
		t.Fatalf("clear duck.sidechain = none: %d %+v\n%s", cleared.Code, cleared.Body, cleared.Score)
	}
	// Set group bus comp sidechain via /api/mixer.
	busSC := mixerRoute(t, path, studioEdit{Path: "bus_glue.sidechain", Value: json.RawMessage(`"kick"`)})
	if busSC.Code != http.StatusOK || !bytes.Contains(busSC.Score, []byte("sidechain = kick")) {
		t.Fatalf("set bus_glue.sidechain = kick: %d %+v\n%s", busSC.Code, busSC.Body, busSC.Score)
	}
}

func TestStudioMixerAddAndRemoveBus(t *testing.T) {
	handler, path := studioMixerTestHandler(t, studioMixerScore)
	rev := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return studioRevision(b)
	}
	added := studioCall(t, handler, "/api/mixer", map[string]any{
		"revision": rev(), "action": "add-bus", "name": "synths", "out": "music", "level": "-3dB",
	})
	if added.Code != http.StatusOK {
		t.Fatalf("add-bus: %d %s", added.Code, added.Body.String())
	}
	scoreBytes, _ := os.ReadFile(path)
	if !bytes.Contains(scoreBytes, []byte("bus synths {")) || !bytes.Contains(scoreBytes, []byte("out = music")) {
		t.Fatalf("add-bus did not write declaration:\n%s", scoreBytes)
	}
	// Route bass to synths, then verify remove-bus refuses with still_used.
	routed := studioCall(t, handler, "/api/mixer", map[string]any{
		"revision": rev(), "path": "bass.out", "value": "synths",
	})
	if routed.Code != http.StatusOK {
		t.Fatalf("route bass.out: %d %s", routed.Code, routed.Body.String())
	}
	blocked := studioCall(t, handler, "/api/mixer", map[string]any{
		"revision": rev(), "action": "remove-bus", "bus": "synths",
	})
	if blocked.Code != http.StatusUnprocessableEntity || !strings.Contains(blocked.Body.String(), `"still_used"`) || !strings.Contains(blocked.Body.String(), "track bass out") {
		t.Fatalf("expected still_used refusal, got %d %s", blocked.Code, blocked.Body.String())
	}
	// Unroute bass back to music, then remove-bus succeeds and undo restores it.
	unrouted := studioCall(t, handler, "/api/mixer", map[string]any{
		"revision": rev(), "path": "bass.out", "value": "music",
	})
	if unrouted.Code != http.StatusOK {
		t.Fatalf("unroute bass.out: %d %s", unrouted.Code, unrouted.Body.String())
	}
	removed := studioCall(t, handler, "/api/mixer", map[string]any{
		"revision": rev(), "action": "remove-bus", "bus": "synths",
	})
	if removed.Code != http.StatusOK {
		t.Fatalf("remove-bus: %d %s", removed.Code, removed.Body.String())
	}
	scoreBytes, _ = os.ReadFile(path)
	if bytes.Contains(scoreBytes, []byte("bus synths")) {
		t.Fatalf("bus synths still present after remove-bus:\n%s", scoreBytes)
	}
	undone := studioCall(t, handler, "/api/undo", map[string]any{"revision": rev()})
	if undone.Code != http.StatusOK {
		t.Fatalf("undo remove-bus: %d %s", undone.Code, undone.Body.String())
	}
	scoreBytes, _ = os.ReadFile(path)
	if !bytes.Contains(scoreBytes, []byte("bus synths")) {
		t.Fatalf("undo did not restore bus synths:\n%s", scoreBytes)
	}

	// Edition-1 score requires confirmation for add-bus.
	legacy, err := os.ReadFile(filepath.Join("..", "..", "examples", "fx", "delay-send.cicada"))
	if err != nil {
		t.Fatal(err)
	}
	ed1Handler, ed1Path := studioMixerTestHandler(t, string(legacy))
	ed1Rev := studioRevision(legacy)
	ed1Blocked := studioCall(t, ed1Handler, "/api/mixer", map[string]any{"revision": ed1Rev, "action": "add-bus", "name": "drums"})
	if ed1Blocked.Code != http.StatusConflict || !strings.Contains(ed1Blocked.Body.String(), `"upgradeRequired":true`) {
		t.Fatalf("edition-1 add-bus gate: %d %s", ed1Blocked.Code, ed1Blocked.Body.String())
	}
	ed1Confirmed := studioCall(t, ed1Handler, "/api/mixer", map[string]any{"revision": ed1Rev, "action": "add-bus", "name": "drums", "confirmUpgrade": true})
	if ed1Confirmed.Code != http.StatusOK {
		t.Fatalf("edition-1 confirmed add-bus: %d %s", ed1Confirmed.Code, ed1Confirmed.Body.String())
	}
	upgradedBytes, _ := os.ReadFile(ed1Path)
	if !bytes.HasPrefix(upgradedBytes, []byte("cicada 2\n")) || !bytes.Contains(upgradedBytes, []byte("bus drums {")) {
		t.Fatalf("edition-1 confirmed add-bus score:\n%s", upgradedBytes)
	}
}

// The strip of a mid or side EQ lists its channel, so it does not look like a
// stereo EQ: the setting comes from the host-only row fx.eq.channel, shows the
// written word, offers the three words, and is not a live control. A stereo EQ
// on a track that has live controls keeps its strip as it was (the live
// settings of the track's own rows), the same rule that keeps the dynamic
// settings off it.
func TestStudioMixerShowsEQChannel(t *testing.T) {
	source := `cicada 2
tempo 120
key a minor

fx sides eq { channel = side type = highpass frequency = 150Hz q = 0.5412 }
fx mud eq { channel = mid type = peak frequency = 250Hz gain = -2dB }

bus music {}
bus sfx {}
bus drums {
  out = master
  insert = mud
}

track pad acid {
  insert = sides
  out = music
}
track kick acid {
  out = drums
}

pattern p1 acid { 1 . 5 . }
scene main { pad = p1 kick = p1 }
song { main }
`
	handler, _ := studioMixerTestHandler(t, source)
	response := studioCall(t, handler, "/api/mixer", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("mixer view: %d %s", response.Code, response.Body.String())
	}
	var view studioMixerView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	found := map[string]mixerField{}
	for _, fx := range view.Effects {
		for _, field := range fx.Fields {
			if field.Descriptor.ID == "fx.eq.channel" {
				found[fx.Name] = field
			}
		}
	}
	for name, want := range map[string]string{"sides": "side", "mud": "mid"} {
		field, ok := found[name]
		if !ok {
			t.Fatalf("the strip of %s lists no channel field (effects: %+v)", name, view.Effects)
		}
		if field.Value != want {
			t.Errorf("%s channel value = %v, want %q", name, field.Value, want)
		}
		if strings.Join(field.Descriptor.Values, ",") != "stereo,mid,side" {
			t.Errorf("%s channel values = %v", name, field.Descriptor.Values)
		}
		if field.Descriptor.Live || field.Address != "" {
			t.Errorf("%s channel is live: %+v", name, field)
		}
	}
}

// The strip of a keyed dynamic EQ lists dyn_attack, dyn_release and
// key_highpass beside its other settings (they are host-only rows, so the
// strip of an EQ with live controls does not list them, as it does not list
// dyn_thresh), with the written value or the default, and none is live.
func TestStudioMixerShowsDynamicEQTimingAndKey(t *testing.T) {
	source := `cicada 2
tempo 120
key a minor

fx duck eq { type = low_shelf frequency = 300Hz dyn_thresh = -26dB dyn_range = -9dB sidechain = kick dyn_release = 300ms key_highpass = 150Hz }

bus music {}
bus sfx {}

track kick drums {
  out = music
}
track bass acid {
  insert = duck
  out = music
}

pattern p1 acid { 1 . 5 . }
scene main { bass = p1 }
song { main }
`
	handler, _ := studioMixerTestHandler(t, source)
	response := studioCall(t, handler, "/api/mixer", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("mixer view: %d %s", response.Code, response.Body.String())
	}
	var view studioMixerView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	found := map[string]mixerField{}
	for _, fx := range view.Effects {
		for _, field := range fx.Fields {
			if fx.Name == "duck" {
				found[field.Descriptor.Source] = field
			}
		}
	}
	for name, want := range map[string]any{"dyn_attack": 5.0, "dyn_release": 300.0, "key_highpass": 150.0} {
		field, ok := found[name]
		if !ok {
			t.Fatalf("the strip of the dynamic EQ lists no %s (it lists %d fields)", name, len(found))
		}
		if field.Value != want {
			t.Errorf("%s value = %v, want %v", name, field.Value, want)
		}
		if field.Descriptor.Live || field.Address != "" {
			t.Errorf("%s is live: %+v", name, field)
		}
	}
}

func TestStudioMixerMasterPolishChain(t *testing.T) {
	const src = `cicada 2
tempo 120
fx bands multiband { ratio = 1.5 }
fx shine drive { mode = exciter mix = 0.15 }
fx image width { bass_mono = 120Hz }
fx safe limiter {}
master { insert = bands -> shine -> image -> safe }
track bass acid {}
pattern p { 1 . }
scene main { bass = p }
song { main }
`
	handler, _ := studioMixerTestHandler(t, src)
	response := studioCall(t, handler, "/api/mixer", nil)
	var view studioMixerView
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &view) != nil {
		t.Fatal(response.Body.String())
	}
	m := view.Master
	if !m.InsertOK || !m.Fields["insert"].Supported || strings.Join(m.Inserts, ",") != "bands,shine,image,safe" {
		t.Fatalf("master insert chain %v unavailable: %q %q", m.Inserts, m.InsertWhy, m.Fields["insert"].Reason)
	}
	score, _ := notation.Parse([]byte(src + "fx bad chorus {}\n"))
	for _, names := range [][]string{{"bad"}, {"unknown"}, make([]string, 17)} {
		if ok, why := mixerInsertCapability("master", "master", names, score); ok || why == "" {
			t.Fatalf("unsupported chain %v: ok=%v reason=%q", names, ok, why)
		}
	}
}
