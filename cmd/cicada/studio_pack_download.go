package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"m31labs.dev/cicada/host/audition"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/padsampler"
	"m31labs.dev/cicada/host/recording"
)

func (s *studio) downloadInstrumentPack(w http.ResponseWriter, r *http.Request) {
	var request struct{ CatalogURL, SHA256, ID, Tier string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil {
		studioJSON(w, 400, map[string]string{"error": "invalid pack download request"})
		return
	}
	if !instrumentpack.ValidPath(request.ID) || filepath.Base(request.ID) != request.ID || request.Tier != "" && request.Tier != "hq16" && request.Tier != "lossless" {
		studioJSON(w, 422, map[string]string{"error": "choose a pack and download quality"})
		return
	}
	if request.Tier == "" {
		request.Tier = instrumentpack.DefaultTier
	}
	if len(request.SHA256) != 64 {
		studioJSON(w, 422, map[string]string{"error": "catalog SHA-256 pin required"})
		return
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		studioJSON(w, 422, map[string]any{"error": err.Error()})
		return
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	download := func(id string) (manifest, pin string, err error) {
		relative := filepath.Join("packs", id+"-"+request.Tier+"-"+request.SHA256[:16])
		selected, err := instrumentpack.Download(r.Context(), client, request.CatalogURL, request.SHA256, id, request.Tier, filepath.Join(root, relative))
		return filepath.ToSlash(filepath.Join(relative, "manifest.json")), selected.SHA256, err
	}
	id := request.ID
	if id == "full-kit" {
		id = "full-kit-shells"
	}
	manifest, pin, err := download(id)
	if err != nil {
		studioJSON(w, 422, map[string]string{"error": err.Error()})
		return
	}
	declaration := fmt.Sprintf("sampler %s { pack = %q sha256 = %q root = c4 voices = 16 }", id, manifest, pin)
	result := map[string]string{"manifest": manifest, "sha256": pin, "tier": request.Tier, "declaration": declaration}
	if request.ID == "full-kit" {
		metalManifest, metalPin, err := download("full-kit-metals")
		if err != nil {
			studioJSON(w, 422, map[string]any{"error": err.Error()})
			return
		}
		result["metalManifest"], result["metalSHA256"] = metalManifest, metalPin
	}
	studioJSON(w, 200, result)
}

func (s *studio) importSFZPack(w http.ResponseWriter, r *http.Request) {
	var input struct{ Path, Name string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		studioJSON(w, 400, map[string]string{"error": "choose an SFZ file and name"})
		return
	}
	rootPath, err := studioProjectRoot(s.path)
	if err == nil {
		err = publishSFZ(w, rootPath, input.Path, input.Name)
	}
	if err != nil {
		studioJSON(w, 422, map[string]string{"error": err.Error()})
	}
}

func publishSFZ(w http.ResponseWriter, projectRoot, source, name string) error {
	root, err := os.OpenRoot(projectRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	pack, err := recording.BuildSFZ(root.FS(), source, name)
	if err != nil {
		return err
	}
	return publishPreparedPack(w, projectRoot, "sfz", pack)
}

func (s *studio) prepareAcousticPack(w http.ResponseWriter, r *http.Request) {
	var input struct{ ID string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "choose an acoustic instrument"})
		return
	}
	root, err := studioProjectRoot(s.path)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		client := &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		var pack *recording.Pack
		pack, err = recording.BuildAcoustic(ctx, client, input.ID)
		if err == nil {
			err = publishPreparedPack(w, root, "acoustic", pack)
		}
	}
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
	}
}

func publishPreparedPack(w http.ResponseWriter, projectRoot, kind string, pack *recording.Pack) error {
	// Check the complete mapping through the normal bank loader before
	// moving the generated files into their permanent project path.
	tmp, err := os.MkdirTemp("", "cicada-pack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	stage := filepath.Join(tmp, "pack")
	if err := pack.Write(stage); err != nil {
		return err
	}
	if _, err := instrumentpack.Load(stage, "manifest.json", pack.Pin); err != nil {
		return fmt.Errorf("sample mapping cannot be played as a Cicada pack: %w", err)
	}
	relative := filepath.Join("packs", pack.Manifest.ID+"-"+kind+"-"+pack.Pin[:16])
	if err := pack.Write(filepath.Join(projectRoot, relative)); err != nil {
		return err
	}
	manifest := filepath.ToSlash(filepath.Join(relative, "manifest.json"))
	studioJSON(w, 200, map[string]string{"id": pack.Manifest.ID, "manifest": manifest, "sha256": pack.Pin, "description": pack.Manifest.Description})
	return nil
}

func (s *studio) samplePackPreview(w http.ResponseWriter, r *http.Request) {
	root, err := studioProjectRoot(s.path)
	if err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	manifest, pin := r.URL.Query().Get("manifest"), r.URL.Query().Get("sha256")
	if !strings.HasPrefix(manifest, "packs/") {
		http.Error(w, "choose a verified sample pack in this project", 422)
		return
	}
	serveSamplePackPreview(w, root, manifest, pin)
}

func serveSamplePackPreview(w http.ResponseWriter, root, manifest, pin string) {
	audio, err := samplePackPreviewAudio(root, manifest, pin)
	if err == nil {
		err = writeSamplePackPreview(w, audio)
	}
	if err != nil {
		http.Error(w, err.Error(), 422)
	}
}

func samplePackPreviewAudio(root, manifest, pin string) (audition.Audio, error) {
	cap, _ := instrumentpack.NewResidentCap(0)
	const rate = 48000
	bank, err := cap.Load(root, manifest, pin, rate)
	if err != nil {
		return audition.Audio{}, err
	}
	voice, err := bank.New(rate)
	if err != nil {
		return audition.Audio{}, err
	}
	var playable []uint8
	for pitch := range 128 {
		if _, _, ok := voice.AttackVelocityRange(uint8(pitch)); ok {
			playable = append(playable, uint8(pitch))
		}
	}
	if len(playable) == 0 {
		return audition.Audio{}, fmt.Errorf("the pack contains no playable notes")
	}
	note := samplePackPreviewNote(playable, bank.Manifest.Zones)
	looped := slices.ContainsFunc(bank.Manifest.Zones, func(z instrumentpack.Zone) bool {
		return z.Loop && !z.Release && z.Gain > 0 && z.KeyLow <= int(note) && int(note) <= z.KeyHigh
	})
	spacing, held, lastHeld, frames := rate, rate/3, rate/3, rate*4
	if looped {
		spacing, held, lastHeld, frames = 2*rate, rate, 3*rate, 8*rate
	}
	audio := audition.Audio{Rate: rate, Left: make([]float32, frames), Right: make([]float32, frames)}
	for i, preferred := range []int{32, 82, 116} {
		velocity := nearestPackVelocity(voice, note, preferred)
		handle, err := voice.NoteOn(note, velocity)
		if err != nil {
			return audition.Audio{}, err
		}
		at := i * spacing
		release, end := at+held, at+spacing
		if i == 2 {
			release, end = at+lastHeld, frames
		}
		voice.Render(audio.Left[at:release], audio.Right[at:release])
		voice.NoteOff(handle)
		voice.Render(audio.Left[release:end], audio.Right[release:end])
	}
	return audio, nil
}

// Favor recorded dynamics when only part of a bank has multiple layers.
func samplePackPreviewNote(playable []uint8, zones []instrumentpack.Zone) uint8 {
	middle := playable[len(playable)/2]
	note, nearest := middle, 128
	for _, pitch := range playable {
		n := int(pitch)
		distance := max(n-int(middle), int(middle)-n)
		if distance >= nearest {
			continue
		}
		layer := 0
		for _, z := range zones {
			if z.Release || z.Gain <= 0 || n < z.KeyLow || n > z.KeyHigh {
				continue
			}
			if layer != 0 && layer != z.Layer {
				note, nearest = pitch, distance
				break
			}
			layer = z.Layer
		}
	}
	return note
}

func writeSamplePackPreview(w http.ResponseWriter, audio audition.Audio) error {
	// Use one gain for the whole preview so a louder source does not dominate
	// browsing and the recorded velocity differences remain audible.
	var peak float64
	for i, left := range audio.Left {
		peak = max(peak, math.Abs(float64(left)), math.Abs(float64(audio.Right[i])))
	}
	if peak > .001 {
		gain := float32(.18 / peak)
		for i := range audio.Left {
			audio.Left[i] *= gain
			audio.Right[i] *= gain
		}
	}
	return writeStudioAudioWAV(w, audio)
}

func writeStudioAudioWAV(w http.ResponseWriter, audio audition.Audio) error {
	data, err := padsampler.WAV(audio)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
	return nil
}

// Maps can leave gaps between velocity layers. Pick a playable strength for
// each preview hit so a gap cannot stop the rest of the audition.
func nearestPackVelocity(voice interface{ HasAttackZone(uint8, uint8) bool }, note uint8, preferred int) uint8 {
	for distance := range 127 {
		for _, velocity := range [2]int{preferred - distance, preferred + distance} {
			if velocity >= 1 && velocity <= 127 && voice.HasAttackZone(note, uint8(velocity)) {
				return uint8(velocity)
			}
		}
	}
	return 0
}
