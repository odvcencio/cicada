package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/kernel/voice/sample"
	"m31labs.dev/cicada/project"
)

// browserTakeFixture builds the browser take as Go capture timing records:
// two count-in preroll frames (the first block's engine frame is -2), a
// two-frame device gap before the second block, and three trailing lost
// frames the worker never delivered (rawFrames 13 over 8 written frames).
func browserTakeFixture(t *testing.T) *studioBrowserTake {
	t.Helper()
	const rate, channels, countInFrames = 48000, 2, 2
	left := []float32{0, .125, .25, .375, .5, .625, .75, .875}
	right := []float32{0, -.125, -.25, -.375, -.5, -.625, -.75, -.875}
	pcm := make([]byte, 0, len(left)*channels*4)
	for i := range left {
		for _, value := range []float32{left[i], right[i]} {
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], math.Float32bits(value))
			pcm = append(pcm, b[:]...)
		}
	}
	first := capture.Block{EngineEpoch: 1, DeviceEpoch: 7, EngineFrame: -countInFrames, SampleRate: rate, Period: 4, Frames: 4, Layout: capture.LayoutStereo}
	second := capture.Block{EngineEpoch: 1, DeviceEpoch: 7, EngineFrame: 2, DeviceFrame: 4, SampleRate: rate, Period: 4, Frames: 4, Layout: capture.LayoutStereo, Flags: capture.QueueOverrun, GapFrames: 2}
	return &studioBrowserTake{Rate: rate, Channels: channels, PCM: pcm, RawFrames: 13, Incomplete: true, Blocks: []studioBrowserBlock{
		{Timing: first, RawFrame: 0, Offset: 0, Length: 32},
		{Timing: second, RawFrame: 6, Offset: 32, Length: 32},
	}}
}

func browserImportEdit(t *testing.T, s *studio, captureID string) studioEdit {
	t.Helper()
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	take := browserTakeFixture(t)
	take.CaptureID = captureID
	return studioEdit{Action: "import", Revision: studioRevision(source), SourceRevision: studioProjectReceipt(t, s.path), Track: "vox", Scene: "main", Capture: take}
}

func assertTakeSampler(t *testing.T, s *studio, id string, left, right []float32) {
	t.Helper()
	source, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := compileStudioSource(s.path, source)
	if err != nil {
		t.Fatal(err)
	}
	var asset project.Asset
	var clip project.Clip
	for _, a := range p.Assets {
		if a.Name == id {
			asset = a
		}
	}
	for _, c := range p.Clips {
		if c.Name == id+"-clip" {
			clip = c
		}
	}
	if clip.Asset != asset.Name || asset.Name == "" || asset.Source != "recorded" || p.Scenes[0].Bindings["vox"] != clip.Name {
		t.Fatalf("published asset/clip is not selected: %+v / %+v", asset, clip)
	}
	region, err := sampleasset.LoadRegion(takeRoot(s.path), asset, clip.StartFrame, clip.EndFrame, 60, false)
	if err != nil {
		t.Fatal(err)
	}
	voice, err := sample.New(48000, region)
	if err != nil {
		t.Fatal(err)
	}
	if err := voice.NoteOn(60, 127); err != nil {
		t.Fatal(err)
	}
	gotLeft, gotRight := make([]float32, len(left)), make([]float32, len(right))
	voice.Render(gotLeft, gotRight)
	for i := range left {
		if math.Float32bits(gotLeft[i]) != math.Float32bits(left[i]) || math.Float32bits(gotRight[i]) != math.Float32bits(right[i]) {
			t.Fatalf("sampler frame %d: %v/%v != captured %v/%v", i, gotLeft[i], gotRight[i], left[i], right[i])
		}
	}
	response := studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "audition", Revision: studioRevision(source), TakeID: id, Sample: &studioSampleRequest{Root: 60, Note: 60}})
	if response.Code != http.StatusOK {
		t.Fatalf("published audition: %d %s", response.Code, response.Body)
	}
	wav := response.Body.Bytes()
	if len(wav) < 44+len(left)*8 || response.Header().Get("Content-Type") != "audio/wav" {
		t.Fatal("audition did not return float32 WAV")
	}
	for i := range left {
		if binary.LittleEndian.Uint32(wav[44+i*8:]) != math.Float32bits(left[i]) || binary.LittleEndian.Uint32(wav[48+i*8:]) != math.Float32bits(right[i]) {
			t.Fatalf("audition changed captured PCM at frame %d", i)
		}
	}
	if p.Tracks[0].Kind != "audio" || p.Scenes[0].Bindings["vox"] != clip.Name {
		t.Fatal("sampler preparation mutated the project")
	}
	t.Logf("METRIC capture_journal_asset_sampler_frames=%d channels=2 max_sample_difference=0", len(left))
}

func TestCapturedTakePublishesAndRendersExactSamples(t *testing.T) {
	t.Run("native", func(t *testing.T) {
		s := newTakeStudio(t, t.TempDir())
		id := captureTestTake(t, s)
		if err := s.commitTake(id, studioRevision([]byte(audioTakeScore)), nil); err != nil {
			t.Fatal(err)
		}
		left, right := make([]float32, 48), make([]float32, 48)
		for i := range left {
			left[i], right[i] = float32(i)/48, -float32(i)/24
		}
		assertTakeSampler(t, s, id, left, right)
		source, err := os.ReadFile(s.path)
		if err != nil {
			t.Fatal(err)
		}
		// Exercise A's parsed sampler table, including its voice count and root.
		source = append(source, []byte(fmt.Sprintf("\nsampler recorded { asset = %s root = c4 mode = oneshot voices = 2 }\n", id))...)
		p, err := compileStudioSource(s.path, source)
		if err != nil {
			t.Fatal(err)
		}
		pool, err := sampleasset.LoadSampler(takeRoot(s.path), p, "recorded")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.NoteOn(60, 127); err != nil {
			t.Fatal(err)
		}
		gotLeft, gotRight := make([]float32, 48), make([]float32, 48)
		pool.Render(gotLeft, gotRight)
		for i := range left {
			if gotLeft[i] != left[i] || gotRight[i] != right[i] {
				t.Fatalf("declared sampler changed recorded frame %d", i)
			}
		}
	})
	t.Run("browser-preroll-and-gaps", func(t *testing.T) {
		s := newTakeStudio(t, t.TempDir())
		response := studioCall(t, s.routes(), "/api/takes", browserImportEdit(t, s, "capture-preroll-1"))
		if response.Code != http.StatusOK {
			t.Fatalf("browser publication: %d %s", response.Code, response.Body)
		}
		var result struct {
			Take           string         `json:"take"`
			CaptureReceipt captureReceipt `json:"captureReceipt"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.CaptureReceipt.CaptureID != "capture-preroll-1" || result.CaptureReceipt.JournalID != result.Take ||
			result.CaptureReceipt.Status != captureReceiptCommitted || result.CaptureReceipt.Digest == "" ||
			result.CaptureReceipt.Revision != studioRevision([]byte(audioTakeScore)) || result.CaptureReceipt.AfterRevision == "" ||
			result.CaptureReceipt.SourceRevision == "" || result.CaptureReceipt.AfterSourceRevision == "" ||
			result.CaptureReceipt.AfterSourceRevision == result.CaptureReceipt.SourceRevision {
			t.Fatalf("committed capture receipt missing fields: %+v", result.CaptureReceipt)
		}
		left := []float32{.25, .375, 0, 0, .5, .625, .75, .875, 0, 0, 0}
		right := []float32{-.25, -.375, 0, 0, -.5, -.625, -.75, -.875, 0, 0, 0}
		assertTakeSampler(t, s, result.Take, left, right)
		take, err := s.takes.Get(result.Take)
		if err != nil || take.Frames != 13 || !take.Incomplete || take.FirstBlock.Placement.EngineFrame != -2 {
			t.Fatalf("raw duration, loss or preroll lost: %+v, %v", take, err)
		}
	})
}

func TestBrowserTakeConflictRetainsPublishedAudio(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	edit := browserImportEdit(t, s, "capture-conflict-1")
	current := []byte(audioTakeScore + "// concurrent source edit\n")
	if err := os.WriteFile(s.path, current, 0600); err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, s.routes(), "/api/takes", edit)
	if response.Code != http.StatusConflict {
		t.Fatalf("revision race: %d %s", response.Code, response.Body)
	}
	takes := s.takes.Takes()
	if len(takes) != 1 || takes[0].Stage != takejournal.Conflict || takes[0].Frames != 13 {
		t.Fatalf("conflicted audio lost: %+v", takes)
	}
	var conflict struct {
		Take           string         `json:"take"`
		CaptureReceipt captureReceipt `json:"captureReceipt"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if conflict.Take != takes[0].ID || conflict.CaptureReceipt.JournalID != takes[0].ID || conflict.CaptureReceipt.Status != captureReceiptConflict {
		t.Fatalf("409 did not keep the existing journal ID and conflict receipt: %+v", conflict)
	}
	response = studioCall(t, s.routes(), "/api/takes", studioEdit{Action: "recover", Revision: studioRevision(current), SourceRevision: studioProjectReceipt(t, s.path), TakeID: takes[0].ID})
	if response.Code != http.StatusOK {
		t.Fatalf("explicit recovery: %d %s", response.Code, response.Body)
	}
}

func TestAudioScoreCaptureBackingPreservesProjectAndIndices(t *testing.T) {
	s := newTakeStudio(t, t.TempDir())
	before, err := project.CanonicalJSON(s.lastGoodProject)
	if err != nil {
		t.Fatal(err)
	}
	response := studioCall(t, s.routes(), "/api/kernel-image?rate=48000&capture=1", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("capture accompaniment: %d %s", response.Code, response.Body)
	}
	audio, _ := simulatedCaptureAudio(256, zeroAudioSource{})
	s.transport.audio, s.transport.sampleRate = audio, 48000
	s.transport.audioOptions.InputEnabled = true
	r, err := capture.NewRecorder(4, 256, 2, func(capture.RecordedBlock, [][]float32) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := s.transport.armCapture(r); err != nil {
		t.Fatal(err)
	}
	if err := s.transport.startCapture(capture.Calibration{}); err != nil {
		t.Fatal(err)
	}
	if index, ok := s.transport.stream.TrackIndex("vox"); !ok || index != 0 {
		t.Fatal("capture changed track indices")
	}
	s.transport.stop()
	if err := s.transport.disarmCapture(); err != nil {
		t.Fatal(err)
	}
	after, err := project.CanonicalJSON(s.lastGoodProject)
	if err != nil || string(before) != string(after) {
		t.Fatal("capture backing changed the project")
	}
}

func TestAudioOnlyCaptureBacking(t *testing.T) {
	for _, host := range []string{"native", "browser"} {
		t.Run(host, func(t *testing.T) {
			s := newTakeStudio(t, t.TempDir())
			id := captureTestTake(t, s)
			if err := s.commitTake(id, studioRevision([]byte(audioTakeScore)), nil); err != nil {
				t.Fatal(err)
			}
			source, err := os.ReadFile(s.path)
			if err != nil {
				t.Fatal(err)
			}
			text := strings.ReplaceAll(string(source), "track bass acid {}\n", "")
			text = strings.ReplaceAll(text, "pattern pulse acid steps=4 { 1 . 5 . }\n", "")
			text = strings.ReplaceAll(text, "bass = pulse ", "")
			if err := os.WriteFile(s.path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			p, err := compileStudioSource(s.path, []byte(text))
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Patterns) != 0 || len(p.Clips) == 0 {
				t.Fatal("fixture is not audio only")
			}
			before, err := project.CanonicalJSON(p)
			if err != nil {
				t.Fatal(err)
			}
			if host == "browser" {
				response := studioCall(t, s.routes(), "/api/kernel-image?rate=48000&capture=1", nil)
				if response.Code != http.StatusOK {
					t.Fatalf("browser capture preparation: %d %s", response.Code, response.Body)
				}
			} else {
				audio, _ := simulatedCaptureAudio(256, zeroAudioSource{})
				s.transport.audio, s.transport.sampleRate = audio, 48000
				s.transport.audioOptions.InputEnabled = true
				r, err := capture.NewRecorder(4, 256, 2, func(capture.RecordedBlock, [][]float32) error { return nil })
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				if err := s.transport.armCapture(r); err != nil {
					t.Fatal(err)
				}
				if err := s.transport.startCapture(capture.Calibration{}); err != nil {
					t.Fatal(err)
				}
				if index, ok := s.transport.stream.TrackIndex("vox"); !ok || index != 0 {
					t.Fatal("capture changed track index")
				}
				s.transport.stop()
				if err := s.transport.disarmCapture(); err != nil {
					t.Fatal(err)
				}
			}
			backing := captureBacking(p)
			if err := project.ValidateProject(backing); err != nil {
				t.Fatal(err)
			}
			if backing.Scenes[0].Bindings["vox"] != id+"-clip" || len(backing.Assets) != len(p.Assets) || len(backing.Clips) != len(p.Clips) {
				t.Fatal("capture removed the previous audio take")
			}
			after, err := project.CanonicalJSON(p)
			if err != nil || string(before) != string(after) {
				t.Fatal("capture changed original project")
			}
		})
	}
}
