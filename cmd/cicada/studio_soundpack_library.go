package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/host/recording"
)

func studioSoundpackLibraryDir() (string, error) {
	profile, err := studioProfileDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(profile, "soundpacks"), nil
}

func (s *studio) listSoundpackLibrary(w http.ResponseWriter, _ *http.Request) {
	dir, err := studioSoundpackLibraryDir()
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	library, err := recording.ListVisualSoundpacks(dir)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	studioJSON(w, http.StatusOK, library)
}

func (s *studio) saveSoundpackToLibrary(w http.ResponseWriter, r *http.Request) {
	input, ok := readVisualMapRequest(w, r)
	if !ok {
		return
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	entry, err := saveLibrarySoundpack(root, []byte(input.Source))
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	respondLibraryPack(w, entry)
}

func saveLibrarySoundpack(root string, source []byte) (recording.VisualLibraryEntry, error) {
	dir, err := studioSoundpackLibraryDir()
	if err == nil {
		err = os.MkdirAll(dir, 0700)
	}
	if err != nil {
		return recording.VisualLibraryEntry{}, err
	}
	entry, err := recording.CopyVisualSoundpack(root, dir, source)
	if err != nil {
		return entry, err
	}
	removed := false
	err = recording.UpdateVisualLibrary(dir, recording.VisualLibraryChange{Version: recording.VisualLibraryChangeVersion, SHA256: entry.SHA256, Removed: &removed})
	return entry, err
}

func (s *studio) prepareLibrarySoundpack(w http.ResponseWriter, r *http.Request) {
	var input struct {
		SHA256 string `json:"sha256"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil || d.Decode(new(any)) != io.EOF {
		visualSamplerError(w, fmt.Errorf("choose one saved soundpack version"))
		return
	}
	dir, err := studioSoundpackLibraryDir()
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	manifest, err := recording.VisibleVisualSoundpackManifest(dir, input.SHA256)
	if err != nil {
		soundpackLibraryError(w, err)
		return
	}
	source, err := recording.ReadVisualMap(dir, manifest, input.SHA256)
	if err != nil {
		soundpackLibraryError(w, err)
		return
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	entry, err := recording.CopyVisualSoundpack(dir, root, source)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	respondLibraryPack(w, entry)
}

func (s *studio) previewLibrarySoundpack(w http.ResponseWriter, r *http.Request) {
	pin := r.URL.Query().Get("sha256")
	dir, err := studioSoundpackLibraryDir()
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	path, err := recording.VisibleVisualSoundpackManifest(dir, pin)
	if err != nil {
		soundpackLibraryError(w, err)
		return
	}
	serveSamplePackPreview(w, dir, path, pin)
}

func (s *studio) manageLibrarySoundpack(w http.ResponseWriter, r *http.Request) {
	var input recording.VisualLibraryChange
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil || d.Decode(new(any)) != io.EOF {
		visualSamplerError(w, fmt.Errorf("send one soundpack library change"))
		return
	}
	dir, err := studioSoundpackLibraryDir()
	if err == nil {
		err = recording.UpdateVisualLibrary(dir, input)
	}
	if err != nil {
		soundpackLibraryError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func soundpackLibraryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, recording.ErrVisualLibraryRemoved):
		studioJSON(w, http.StatusGone, map[string]string{"error": "Restore this version in Saved soundpacks to use it again."})
	case errors.Is(err, os.ErrNotExist):
		studioJSON(w, http.StatusNotFound, map[string]string{"error": "This soundpack version is missing from the library."})
	default:
		visualSamplerError(w, err)
	}
}

func respondLibraryPack(w http.ResponseWriter, entry recording.VisualLibraryEntry) {
	manifest, _ := recording.VisualSoundpackManifest(entry.SHA256)
	studioJSON(w, http.StatusOK, map[string]string{"id": entry.ID, "manifest": manifest, "sha256": entry.SHA256, "description": entry.Description})
}
