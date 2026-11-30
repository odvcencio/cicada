package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/project"
)

// The profile remembers Studio's own entry points. Usage reads their saved
// sources on demand, including includes and library bindings.
func rememberSoundpackSong(path string) error {
	dir, err := studioSoundpackLibraryDir()
	if err != nil {
		return err
	}
	path = canonicalSoundpackSong(path)
	dir = filepath.Join(dir, "songs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dest := filepath.Join(dir, fmt.Sprintf("%x.score", sha256.Sum256([]byte(path))))
	if _, err := os.Stat(dest); err == nil {
		return nil
	}
	file, err := os.CreateTemp(dir, ".song-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(path)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), dest)
}

func canonicalSoundpackSong(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

type soundpackUsageTrack struct {
	ID         string `json:"id"`
	Updateable bool   `json:"updateable,omitempty"`
	MixState   string `json:"mix_state,omitempty"`
}

type soundpackUsageSong struct {
	Title   string                `json:"title"`
	Path    string                `json:"path"`
	Current bool                  `json:"current,omitempty"`
	Tracks  []soundpackUsageTrack `json:"tracks"`
}

type soundpackUsage struct {
	Version     int                            `json:"version"`
	SHA256      string                         `json:"sha256"`
	Songs       []soundpackUsageSong           `json:"songs"`
	Newer       []recording.VisualLibraryEntry `json:"newer"`
	Checked     int                            `json:"checked"`
	Unavailable int                            `json:"unavailable"`
}

func (s *studio) librarySoundpackUsage(w http.ResponseWriter, r *http.Request) {
	pin := r.URL.Query().Get("sha256")
	if _, err := recording.VisualSoundpackManifest(pin); err != nil {
		visualSamplerError(w, err)
		return
	}
	dir, err := studioSoundpackLibraryDir()
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	library, err := recording.ListVisualSoundpacks(dir)
	if err != nil {
		soundpackLibraryError(w, err)
		return
	}
	entry, ok := soundpackLibraryVersion(library, pin)
	if !ok {
		soundpackLibraryError(w, os.ErrNotExist)
		return
	}
	result := soundpackUsage{Version: 1, SHA256: pin, Songs: []soundpackUsageSong{}, Newer: []recording.VisualLibraryEntry{}}
	for _, candidate := range library.Entries {
		if isNewerSoundpackVersion(entry, candidate) {
			result.Newer = append(result.Newer, candidate)
		}
	}
	current := canonicalSoundpackSong(s.path)
	paths := map[string]bool{current: true}
	registry := filepath.Join(dir, "songs")
	files, err := os.ReadDir(registry)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		visualSamplerError(w, err)
		return
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".score") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(registry, file.Name()))
		if err != nil || !filepath.IsAbs(string(data)) {
			result.Unavailable++
			continue
		}
		paths[canonicalSoundpackSong(string(data))] = true
	}
	for path := range paths {
		if r.Context().Err() != nil {
			return
		}
		song, err := scanSoundpackSong(path, path == current, pin)
		if err != nil {
			result.Unavailable++
			continue
		}
		result.Checked++
		if len(song.Tracks) > 0 {
			result.Songs = append(result.Songs, song)
		}
	}
	slices.SortFunc(result.Songs, func(a, b soundpackUsageSong) int {
		if a.Current != b.Current {
			if a.Current {
				return -1
			}
			return 1
		}
		if cmp := strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Path, b.Path)
	})
	studioJSON(w, http.StatusOK, result)
}

func soundpackLibraryVersion(library recording.VisualLibrary, pin string) (recording.VisualLibraryEntry, bool) {
	for _, list := range [][]recording.VisualLibraryEntry{library.Entries, library.Removed} {
		for _, entry := range list {
			if entry.SHA256 == pin {
				return entry, true
			}
		}
	}
	return recording.VisualLibraryEntry{}, false
}

func isNewerSoundpackVersion(from, to recording.VisualLibraryEntry) bool {
	return from.ID == to.ID && from.SHA256 != to.SHA256 &&
		(to.SavedAt.After(from.SavedAt) || to.SavedAt.Equal(from.SavedAt) && to.SHA256 < from.SHA256)
}

// Usage depends on sampler pins in the score, even when audio has gone
// missing. Scanning a closed score should not open or hash its recordings.
type soundpackSourceFiles struct{ project.OSFiles }

func (soundpackSourceFiles) VerifiesAssets() bool { return false }

func scanSoundpackSong(path string, current bool, pin string) (soundpackUsageSong, error) {
	score, ds, _, err := project.LoadScoreIn(soundpackSourceFiles{}, path, nil)
	if err != nil {
		return soundpackUsageSong{}, err
	}
	for _, d := range ds {
		if d.Severity == "error" {
			return soundpackUsageSong{}, &scoreDiagnosticError{d}
		}
	}
	p, ds := project.FromScore(score)
	for _, d := range ds {
		if d.Severity == "error" {
			return soundpackUsageSong{}, &scoreDiagnosticError{d}
		}
	}
	if p == nil {
		return soundpackUsageSong{}, fmt.Errorf("score cannot be compiled")
	}
	title := p.Title
	if strings.TrimSpace(title) == "" {
		title = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	song := soundpackUsageSong{Title: title, Path: path, Current: current, Tracks: []soundpackUsageTrack{}}
	pinned := map[string]project.Sampler{}
	samplers := map[string]bool{}
	for _, sampler := range p.Samplers {
		samplers[sampler.Name] = sampler.Pack != ""
		if sampler.Pack != "" && sampler.SHA256 == pin {
			pinned[sampler.Name] = sampler
		}
	}
	kits := map[string]bool{}
	for _, kit := range p.Kits {
		lanes, _ := project.KitSamplerLanes(kit, nil, samplers)
		for _, lane := range lanes {
			if _, ok := pinned[lane.Sampler]; ok {
				kits[kit.ID] = true
			}
		}
	}
	solo := slices.ContainsFunc(p.Tracks, func(t project.Track) bool { return t.Mixer.Solo })
	for _, track := range p.Tracks {
		if sampler, ok := pinned[track.Kind]; ok {
			song.Tracks = append(song.Tracks, soundpackUsageTrack{ID: track.ID,
				Updateable: current && !strings.Contains(sampler.Name, ".") && recording.IsVisualMap(sampler.Pack, pin),
				MixState:   soundpackTrackMixState(track, solo)})
		} else if kits[track.Kind] {
			song.Tracks = append(song.Tracks, soundpackUsageTrack{ID: track.ID, MixState: soundpackTrackMixState(track, solo)})
		}
	}
	return song, nil
}

func soundpackTrackMixState(track project.Track, solo bool) string {
	switch {
	case track.Mixer.Mute:
		return "muted"
	case solo && !track.Mixer.Solo:
		return "outside_solo"
	default:
		return ""
	}
}
