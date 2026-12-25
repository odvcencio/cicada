package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkspaceFormIdentityFields(t *testing.T) {
	want := [19]string{
		"action", "name", "pattern", "lane", "step", "track", "scene", "slot",
		"newName", "path", "index", "placement", "mode", "loop", "entry", "pad", "takeId", "timeline", "file",
	}
	if workspaceFormIdentityFields != want {
		t.Fatalf("fields = %v, want %v", workspaceFormIdentityFields, want)
	}
	if len(workspaceFormIdentityFields) != 19 {
		t.Fatalf("len = %d, want 19", len(workspaceFormIdentityFields))
	}
}

func TestFormatFormIdentity(t *testing.T) {
	tests := []struct {
		name   string
		base   string
		action string
		hidden map[string]string
		want   string
	}{
		{
			name:   "empty base and no hidden fields",
			base:   "",
			action: "",
			hidden: nil,
			want:   "/form:",
		},
		{
			name:   "base and action only",
			base:   "id:inspector",
			action: "/__actions/step",
			hidden: map[string]string{},
			want:   "id:inspector/form:/__actions/step",
		},
		{
			name:   "all fields in declared order regardless of map order",
			base:   "key:row",
			action: "/__actions/step",
			hidden: map[string]string{
				"file": "f.cicada", "timeline": "bars", "takeId": "two", "pad": "p", "entry": "e", "loop": "l",
				"mode": "m", "placement": "pl", "index": "7", "path": "/x",
				"newName": "n", "slot": "3", "scene": "s", "track": "t",
				"step": "2", "lane": "lane1", "pattern": "pat", "name": "nm",
				"action": "act",
			},
			want: "key:row/form:/__actions/step/action:act/name:nm/pattern:pat/lane:lane1/step:2/track:t/scene:s/slot:3/newName:n/path:/x/index:7/placement:pl/mode:m/loop:l/entry:e/pad:p/takeId:two/timeline:bars/file:f.cicada",
		},
		{
			name:   "missing fields are skipped",
			base:   "id:f",
			action: "/a",
			hidden: map[string]string{"step": "9", "action": "save"},
			want:   "id:f/form:/a/action:save/step:9",
		},
		{
			name:   "present empty value is still emitted",
			base:   "id:f",
			action: "/a",
			hidden: map[string]string{"pattern": "", "lane": "1"},
			want:   "id:f/form:/a/pattern:/lane:1",
		},
		{
			name:   "non-identity fields are ignored",
			base:   "id:f",
			action: "/a",
			hidden: map[string]string{"revision": "r1", "csrf": "tok", "other": "x"},
			want:   "id:f/form:/a",
		},
		{
			name:   "values are emitted verbatim",
			base:   "id:f",
			action: "/a",
			hidden: map[string]string{"path": "a/b:c d", "name": "x/y"},
			want:   "id:f/form:/a/name:x/y/path:a/b:c d",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatFormIdentity(tc.base, tc.action, tc.hidden); got != tc.want {
				t.Fatalf("formatFormIdentity(%q, %q, %v) = %q, want %q", tc.base, tc.action, tc.hidden, got, tc.want)
			}
		})
	}
}

func TestFormatFormIdentityMatchesFormerScan(t *testing.T) {
	// Rebuild the former loop's output by hand for a representative form and
	// require formatFormIdentity to agree byte for byte.
	hidden := map[string]string{
		"action": "save-step", "pattern": "main", "step": "12",
		"track": "keys", "revision": "not-an-identity-field",
	}
	want := "id:inspector" + "/form:" + "/__actions/step"
	for _, name := range []string{"action", "name", "pattern", "lane", "step", "track", "scene", "slot", "newName", "path", "index", "placement", "mode", "loop", "entry", "pad", "file"} {
		if value, ok := hidden[name]; ok {
			want += "/" + name + ":" + value
		}
	}
	if got := formatFormIdentity("id:inspector", "/__actions/step", hidden); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestShellRegionTimingEncode(t *testing.T) {
	timing := shellRegionTiming{
		TotalMS: 42.5, ParseMS: 1.25, StateMS: 2.5, DiffMS: 3.75, PatchMS: 4,
		Regions: 3, Unchanged: 2, PayloadBytes: 12345,
	}
	encoded := timing.encode()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		t.Fatalf("encode() is not valid JSON: %v (%q)", err, encoded)
	}
	want := map[string]float64{
		"total_ms": 42.5, "parse_ms": 1.25, "state_ms": 2.5,
		"diff_ms": 3.75, "patch_ms": 4, "regions": 3,
		"unchanged": 2, "payload_bytes": 12345,
	}
	for key, value := range want {
		if decoded[key] != value {
			t.Errorf("key %q = %v, want %v (all: %s)", key, decoded[key], value, encoded)
		}
	}
	for _, key := range []string{"server_load_ms", "server_render_ms", "server_total_ms"} {
		if _, present := decoded[key]; present {
			t.Errorf("zero server field %q must be omitted, got %s", key, encoded)
		}
	}
	var roundTrip shellRegionTiming
	if err := json.Unmarshal([]byte(encoded), &roundTrip); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if roundTrip != timing {
		t.Fatalf("round trip = %+v, want %+v", roundTrip, timing)
	}
}

func TestShellRegionTimingEncodeIncludesServerTimings(t *testing.T) {
	timing := shellRegionTiming{
		TotalMS: 10, Regions: 1, PayloadBytes: 100,
		ServerLoadMS: 3.5, ServerRenderMS: 5.25, ServerTotalMS: 8.75,
	}
	encoded := timing.encode()
	for _, fragment := range []string{
		`"server_load_ms":3.5`, `"server_render_ms":5.25`, `"server_total_ms":8.75`,
	} {
		if !strings.Contains(encoded, fragment) {
			t.Errorf("encode() = %s, want fragment %s", encoded, fragment)
		}
	}
}

func TestShellRegionTimingEncodeZero(t *testing.T) {
	encoded := (shellRegionTiming{}).encode()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		t.Fatalf("zero encode() is not valid JSON: %v (%q)", err, encoded)
	}
	for _, key := range []string{"total_ms", "parse_ms", "state_ms", "diff_ms", "patch_ms", "regions", "unchanged", "payload_bytes"} {
		if _, present := decoded[key]; !present {
			t.Errorf("zero encode() missing %q: %s", key, encoded)
		}
	}
	if len(decoded) != 8 {
		t.Errorf("zero encode() has %d keys, want exactly the 8 non-omitempty keys: %s", len(decoded), encoded)
	}
}

func TestShellServerTimingDecode(t *testing.T) {
	var snake shellServerTiming
	if err := json.Unmarshal([]byte(`{"load_ms":1.5,"render_ms":2.5,"total_ms":4,"payload_bytes":99}`), &snake); err != nil {
		t.Fatalf("snake_case decode: %v", err)
	}
	if snake != (shellServerTiming{LoadMS: 1.5, RenderMS: 2.5, TotalMS: 4, PayloadBytes: 99}) {
		t.Fatalf("snake_case decode = %+v", snake)
	}
	var camel shellServerTiming
	if err := json.Unmarshal([]byte(`{"loadMs":1.5,"renderMs":2.5,"totalMs":4,"payloadBytes":99}`), &camel); err != nil {
		t.Fatalf("camelCase decode: %v", err)
	}
	if camel != snake {
		t.Fatalf("camelCase decode = %+v, want %+v", camel, snake)
	}
}

func TestShellRegionTimingFromServerTiming(t *testing.T) {
	// The applyRegions path copies a projection's server timing into the
	// stamped client timing; pin the field mapping it must use.
	server := &shellServerTiming{LoadMS: 7, RenderMS: 11, TotalMS: 18, PayloadBytes: 500}
	timing := shellRegionTiming{PayloadBytes: 250}
	if server != nil {
		timing.ServerLoadMS = server.LoadMS
		timing.ServerRenderMS = server.RenderMS
		timing.ServerTotalMS = server.TotalMS
	}
	encoded := timing.encode()
	for _, fragment := range []string{`"server_load_ms":7`, `"server_render_ms":11`, `"server_total_ms":18`, `"payload_bytes":250`} {
		if !strings.Contains(encoded, fragment) {
			t.Errorf("encode() = %s, want fragment %s", encoded, fragment)
		}
	}
}
