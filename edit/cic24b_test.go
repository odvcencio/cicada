package edit

import (
	"encoding/json"
	"strings"
	"testing"
)

const cic24bID = "0123456789abcdef0123456789abcdef"

func cic24bEnvelope(t *testing.T) Envelope {
	t.Helper()
	var env Envelope
	in := `{"version":1,"request_id":"` + cic24bID + `","revision":"rev0","source_revision":"src0","generation":"7","intents":[{"kind":"probe","name":"x"}]}`
	if err := json.Unmarshal([]byte(in), &env); err != nil {
		t.Fatal(err)
	}
	return env
}

func TestCIC24bEnvelopeCarriesRequestIDAndGeneration(t *testing.T) {
	env := cic24bEnvelope(t)
	if env.RequestID != cic24bID || env.Generation != "7" || env.SourceRevision != "src0" {
		t.Fatalf("envelope: %+v", env)
	}
	out, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"request_id":"`+cic24bID+`"`) || !strings.Contains(string(out), `"generation":"7"`) {
		t.Fatalf("marshal drops write preconditions: %s", out)
	}
	var back Envelope
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if back.RequestID != cic24bID || back.Generation != "7" {
		t.Fatalf("round trip: %+v", back)
	}
}

func TestCIC24bValidRequestIDAndGeneration(t *testing.T) {
	for _, good := range []string{cic24bID, strings.Repeat("f", 32)} {
		if !ValidRequestID(good) {
			t.Fatalf("ValidRequestID(%q) = false", good)
		}
	}
	for _, bad := range []string{"", strings.Repeat("a", 31), strings.Repeat("a", 33), strings.Repeat("A", 32), strings.Repeat("g", 32), " " + cic24bID} {
		if ValidRequestID(bad) {
			t.Fatalf("ValidRequestID(%q) = true", bad)
		}
	}
	for _, good := range []string{"0", "1", "17", "999999999999999999999999"} {
		if !ValidGeneration(good) {
			t.Fatalf("ValidGeneration(%q) = false", good)
		}
	}
	for _, bad := range []string{"", "-1", "+1", "1.0", " 1", "1 ", "a", "0x10"} {
		if ValidGeneration(bad) {
			t.Fatalf("ValidGeneration(%q) = true", bad)
		}
	}
}

func TestCIC24bMissingWritePreconditionNamesFirst(t *testing.T) {
	cases := []struct {
		env  Envelope
		want string
	}{
		{Envelope{}, "request_id"},
		{Envelope{RequestID: "short"}, "request_id"},
		{Envelope{RequestID: cic24bID}, "revision"},
		{Envelope{RequestID: cic24bID, Revision: "r"}, "source_revision"},
		{Envelope{RequestID: cic24bID, Revision: "r", SourceRevision: "s"}, "generation"},
		{Envelope{RequestID: cic24bID, Revision: "r", SourceRevision: "s", Generation: "-1"}, "generation"},
		{Envelope{RequestID: cic24bID, Revision: "r", SourceRevision: "s", Generation: "0"}, ""},
	}
	for _, tc := range cases {
		if got := tc.env.MissingWritePrecondition(); got != tc.want {
			t.Fatalf("%+v: missing = %q, want %q", tc.env, got, tc.want)
		}
	}
}

func TestCIC24bRequestHashStableAndSensitive(t *testing.T) {
	env := cic24bEnvelope(t)
	base, err := env.RequestHash("apply", "main.cicada")
	if err != nil {
		t.Fatal(err)
	}
	if len(base) != 64 {
		t.Fatalf("hash = %q, want 64 lowercase hex", base)
	}
	again, err := env.RequestHash("apply", "main.cicada")
	if err != nil || again != base {
		t.Fatalf("hash unstable across calls: %q vs %q (%v)", base, again, err)
	}
	// Transport/attribution-only differences do not change the hash.
	other := env
	other.Author, other.Session, other.DryRun = "someone-else", "s2", true
	if h, err := other.RequestHash("apply", "main.cicada"); err != nil || h != base {
		t.Fatalf("attribution changed hash: %q (%v)", h, err)
	}
	// Target spelling that canonicalizes identically does not change it.
	if h, err := env.RequestHash("apply", "./main.cicada"); err != nil || h != base {
		t.Fatalf("canonical target changed hash: %q (%v)", h, err)
	}
	mutations := []struct {
		name string
		hash func() (string, error)
	}{
		{"operation", func() (string, error) { return env.RequestHash("undo", "main.cicada") }},
		{"target", func() (string, error) { return env.RequestHash("apply", "other.cicada") }},
		{"revision", func() (string, error) { e := env; e.Revision = "rev1"; return e.RequestHash("apply", "main.cicada") }},
		{"source_revision", func() (string, error) {
			e := env
			e.SourceRevision = "src1"
			return e.RequestHash("apply", "main.cicada")
		}},
		{"generation", func() (string, error) { e := env; e.Generation = "8"; return e.RequestHash("apply", "main.cicada") }},
		{"intent", func() (string, error) {
			var e Envelope
			if err := json.Unmarshal([]byte(`{"version":1,"revision":"rev0","source_revision":"src0","generation":"7","intents":[{"kind":"probe","name":"y"}]}`), &e); err != nil {
				return "", err
			}
			return e.RequestHash("apply", "main.cicada")
		}},
		{"scene", func() (string, error) {
			return RequestHash(RequestHashInput{Operation: "instrument-build", Target: "main.cicada", Revision: env.Revision, SourceRevision: env.SourceRevision, Generation: env.Generation, Scene: "verse", KeptHits: []int{0, 2}})
		}},
		{"kept hit", func() (string, error) {
			return RequestHash(RequestHashInput{Operation: "instrument-build", Target: "main.cicada", Revision: env.Revision, SourceRevision: env.SourceRevision, Generation: env.Generation, Scene: "chorus", KeptHits: []int{0, 3}})
		}},
		{"payload", func() (string, error) {
			return RequestHash(RequestHashInput{Operation: "source", Target: "main.cicada", Revision: env.Revision, SourceRevision: env.SourceRevision, Generation: env.Generation, Payload: json.RawMessage(`{"takeId":"t1"}`)})
		}},
	}
	for _, m := range mutations {
		h, err := m.hash()
		if err != nil {
			t.Fatalf("%s mutation: %v", m.name, err)
		}
		if h == base {
			t.Fatalf("%s change did not change request_hash", m.name)
		}
	}
	// Scene and kept hits each change the hash on their own.
	build := func(scene string, kept []int) string {
		h, err := RequestHash(RequestHashInput{Operation: "instrument-build", Target: "main.cicada", Revision: env.Revision, SourceRevision: env.SourceRevision, Generation: env.Generation, Scene: scene, KeptHits: kept})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if build("verse", []int{0, 2}) == build("chorus", []int{0, 2}) {
		t.Fatal("scene change did not change request_hash")
	}
	if build("verse", []int{0, 2}) == build("verse", []int{0, 3}) {
		t.Fatal("kept-hit change did not change request_hash")
	}
	// The explicit-input and envelope forms agree for the same logical request.
	raw, err := env.RawIntents()
	if err != nil {
		t.Fatal(err)
	}
	h, err := RequestHash(RequestHashInput{Operation: "apply", Target: "main.cicada", Revision: env.Revision, SourceRevision: env.SourceRevision, Generation: env.Generation, Intents: raw})
	if err != nil || h != base {
		t.Fatalf("input form %q != envelope form %q (%v)", h, base, err)
	}
}
