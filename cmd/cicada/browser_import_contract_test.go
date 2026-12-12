package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/takejournal"
)

// The browser capture descriptor contract, in Go: the timing block a browser
// recorder posts round-trips through capture.Block JSON, and placement of a
// block with no device timestamps or calibration stays uncalibrated.
func TestBrowserImportContractPlacementIsUncalibratedInGo(t *testing.T) {
	block := capture.Block{
		DeviceEpoch: 7,
		SampleRate:  48000,
		Frames:      8,
		Period:      8,
		Layout:      capture.LayoutMono,
		EngineFrame: 96,
	}
	encoded, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	var decoded capture.Block
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.DeviceEpoch != 7 || decoded.SampleRate != 48000 || decoded.Frames != 8 ||
		decoded.Period != 8 || decoded.Layout != capture.LayoutMono || decoded.EngineFrame != 96 {
		t.Fatalf("descriptor mismatch: %+v", decoded)
	}
	placement := capture.Place(decoded)
	if placement.Confidence != capture.TimingUnavailable || placement.Calibrated || placement.EngineFrame != 96 {
		t.Fatalf("browser block must not claim calibrated timing: %+v", placement)
	}
	// The CW-11 Go timing fixture (count-in preroll, then a gapped block)
	// places the same way: raw engine frames kept, never calibrated.
	take := browserTakeFixture(t)
	if p := capture.Place(take.Blocks[0].Timing); p.EngineFrame != -2 || p.Calibrated || p.Confidence != capture.TimingUnavailable {
		t.Fatalf("preroll block placement: %+v", p)
	}
	if p := capture.Place(take.Blocks[1].Timing); p.EngineFrame != 2 || p.Calibrated || p.Confidence != capture.TimingUnavailable {
		t.Fatalf("gapped block placement: %+v", p)
	}
}

// A browser take whose block journal disagrees with its PCM offsets is
// refused on the domain route before any take is begun or the score changes.
func TestBrowserImportContractCorruptJournalRefusedOnDomainRoute(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	before, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	edit := browserImportEdit(t, s, "capture-corrupt-1")
	edit.Capture.Blocks[1].RawFrame++
	response := studioCall(t, s.domainRoutes(), "/api/takes", edit)
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "inconsistent") {
		t.Fatalf("corrupt journal import: %d %s", response.Code, response.Body.String())
	}
	if takes := s.takes.Takes(); len(takes) != 0 {
		t.Fatalf("corrupt import began a take: %+v", takes)
	}
	after, err := os.ReadFile(s.path)
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("corrupt import changed the score: %q, %v", after, err)
	}
}

// The same import succeeds through the browser-enabled domain routes (no
// page/qualification mux), and the journaled placement stays uncalibrated.
func TestBrowserImportContractImportsOnDomainRoute(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	response := studioCall(t, s.domainRoutes(), "/api/takes", browserImportEdit(t, s, "capture-domain-1"))
	if response.Code != http.StatusOK {
		t.Fatalf("domain browser import: %d %s", response.Code, response.Body.String())
	}
	var result struct {
		Take string `json:"take"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	take, err := s.takes.Get(result.Take)
	if err != nil || take.Stage != takejournal.Committed || take.Frames != 13 || !take.Incomplete {
		t.Fatalf("imported take: %+v, %v", take, err)
	}
	if take.FirstBlock.Placement.EngineFrame != -2 || take.FirstBlock.Placement.Calibrated ||
		take.FirstBlock.Placement.Confidence != capture.TimingUnavailable {
		t.Fatalf("imported placement: %+v", take.FirstBlock.Placement)
	}
}

// The golden in testdata/browser-take is produced by the real browser
// capture adapter and worker (host/web/capture-contract.test.cts), not by
// Go literals: count-in subtraction, gap bookkeeping and the journal shape
// must survive the trip through /api/takes. Regenerate it with
// CICADA_UPDATE_CAPTURE_GOLDEN=1 node --test host/web/capture-contract.test.cts.
func TestBrowserImportContractCaptureJSGoldenImportsOnDomainRoute(t *testing.T) {
	raw, err := os.ReadFile("testdata/browser-take/capture-js.json")
	if err != nil {
		t.Fatal(err)
	}
	var take studioBrowserTake
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&take); err != nil {
		t.Fatal(err)
	}
	if take.Rate != 48000 || take.Channels != 2 || len(take.Blocks) != 2 || !take.Incomplete {
		t.Fatalf("capture-js golden shape: %+v", take)
	}
	first, second := take.Blocks[0].Timing, take.Blocks[1].Timing
	if first.EngineFrame != -2 || first.GapFrames != 0 {
		t.Fatalf("capture-js first block must keep the 2-frame count-in preroll: %+v", first)
	}
	if second.EngineFrame != 4 || second.GapFrames != 2 || second.Flags != capture.QueueOverrun {
		t.Fatalf("capture-js second block must carry the 2-frame gap at frame 4: %+v", second)
	}
	s := newTakeStudio(t, t.TempDir())
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	edit := studioEdit{Action: "import", Revision: studioRevision(source), SourceRevision: studioProjectReceipt(t, s.path), Track: "vox", Scene: "main", Capture: &take}
	response := studioCall(t, s.domainRoutes(), "/api/takes", edit)
	if response.Code != http.StatusOK {
		t.Fatalf("capture-js golden import: %d %s", response.Code, response.Body.String())
	}
	var result struct {
		Take string `json:"take"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	imported, err := s.takes.Get(result.Take)
	if err != nil || imported.Stage != takejournal.Committed || !imported.Incomplete {
		t.Fatalf("imported capture-js take: %+v, %v", imported, err)
	}
	if imported.FirstBlock.Placement.EngineFrame != -2 || imported.FirstBlock.Placement.Calibrated ||
		imported.FirstBlock.Placement.Confidence != capture.TimingUnavailable {
		t.Fatalf("imported capture-js placement: %+v", imported.FirstBlock.Placement)
	}
}

// CW-16 moved these fixtures to domain contracts: no test in the migrated
// files may run Node subprocesses or load the host/web page assets, and the
// old capture page-fixture file is gone (its placement assertions live in
// TestBrowserImportContractPlacementIsUncalibratedInGo above).
func TestBrowserImportContractNoNodePageFixtures(t *testing.T) {
	if _, err := os.Stat("studio_browser_capture_test.go"); !os.IsNotExist(err) {
		t.Fatalf("studio_browser_capture_test.go still present (stat err = %v)", err)
	}
	for _, name := range []string{
		"studio_test.go",
		"studio_recovery_test.go",
		"studio_audio_test.go",
		"studio_keys_module_test.go",
	} {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"exec.Command", "host/web\"", ".cjs\""} {
			if strings.Contains(string(body), banned) {
				t.Errorf("%s still contains %q (page-fixture dependency)", name, banned)
			}
		}
	}
}
