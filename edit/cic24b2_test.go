package edit

import (
	"encoding/json"
	"testing"
)

// Finding 7 (generation half): a generation has one canonical form;
// leading zeros are not valid.
func TestCIC24b2ValidGenerationIsCanonical(t *testing.T) {
	for _, good := range []string{"0", "1", "9", "10", "999999999999999999999999"} {
		if !ValidGeneration(good) {
			t.Fatalf("ValidGeneration(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"00", "01", "007", "0 ", " 0"} {
		if ValidGeneration(bad) {
			t.Fatalf("ValidGeneration(%q) = true, want false (non-canonical)", bad)
		}
	}
}

// Finding 9: RequestHash hashes the client's original intent bytes
// (carried on the envelope at decode time), after canonicalization,
// not this binary's re-encoding of the decoded structs.
func TestCIC24b2RequestHashUsesClientIntentBytes(t *testing.T) {
	env := cic24bEnvelope(t)
	base, err := env.RequestHash("apply", "main.cicada")
	if err != nil {
		t.Fatal(err)
	}
	// The explicit-input form over the client's exact bytes agrees.
	inputHash, err := RequestHash(RequestHashInput{
		Operation: "apply", Target: "main.cicada", Revision: env.Revision,
		SourceRevision: env.SourceRevision, Generation: env.Generation,
		Intents: []json.RawMessage{json.RawMessage(`{ "name" : "x" , "kind" : "probe" }`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if inputHash != base {
		t.Fatalf("client-bytes hash %q != envelope hash %q", inputHash, base)
	}
	// Carried bytes win over the struct encoding: bytes the decoder
	// would never produce (an explicit field a struct omits) change
	// the hash exactly as the same bytes supplied directly do.
	carried := env
	carried.rawIntents = []json.RawMessage{json.RawMessage(`{"kind":"probe","name":"x","zero":0}`)}
	withCarried, err := carried.RequestHash("apply", "main.cicada")
	if err != nil {
		t.Fatal(err)
	}
	direct, err := RequestHash(RequestHashInput{
		Operation: "apply", Target: "main.cicada", Revision: env.Revision,
		SourceRevision: env.SourceRevision, Generation: env.Generation,
		Intents: []json.RawMessage{json.RawMessage(`{"kind":"probe","name":"x","zero":0}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if withCarried != direct {
		t.Fatalf("carried-bytes hash %q != direct hash %q", withCarried, direct)
	}
	if withCarried == base {
		t.Fatal("carried client bytes did not affect the hash (struct encoding was hashed instead)")
	}
	// A replaced intent list (length mismatch with the carried bytes)
	// falls back to encoding the current structs.
	mutated := env
	mutated.Intents = nil
	without, err := mutated.RequestHash("apply", "main.cicada")
	if err != nil {
		t.Fatal(err)
	}
	emptyDirect, err := RequestHash(RequestHashInput{
		Operation: "apply", Target: "main.cicada", Revision: env.Revision,
		SourceRevision: env.SourceRevision, Generation: env.Generation,
		Intents: []json.RawMessage{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if without != emptyDirect {
		t.Fatalf("hash after replacing intents = %q, want encoded-struct hash %q", without, emptyDirect)
	}
}
