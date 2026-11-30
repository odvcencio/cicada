package recording

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"m31labs.dev/cicada/host/instrumentpack"
)

type VisualLibraryEntry struct {
	ID          string    `json:"id"`
	SHA256      string    `json:"sha256"`
	Description string    `json:"description"`
	SavedAt     time.Time `json:"saved_at"`
	Zones       int       `json:"zones"`
	Samples     int       `json:"samples"`
	Bytes       int64     `json:"bytes"`
	KeyLow      int       `json:"key_low"`
	KeyHigh     int       `json:"key_high"`
	VisualLibraryDetails
	RemovedAt *time.Time `json:"removed_at,omitempty"`
}

type VisualLibrary struct {
	Entries    []VisualLibraryEntry `json:"entries"`
	Removed    []VisualLibraryEntry `json:"removed"`
	Unreadable int                  `json:"unreadable"`
}

// VisualSoundpackManifest resolves the path represented by an exact version
// pin. The same relative path is used in the library and each song.
func VisualSoundpackManifest(pin string) (string, error) {
	if !visualHash(pin) {
		return "", fmt.Errorf("choose a saved soundpack version")
	}
	return visualPath(pin), nil
}

// CopyVisualSoundpack admits the source before publishing any files. It
// checks the sample bytes again during the copy, then publishes the map last.
// No library file is linked into a song and identical versions deduplicate.
func CopyVisualSoundpack(from, to string, source []byte) (VisualLibraryEntry, error) {
	var entry VisualLibraryEntry
	pack, err := prepareVisualMap(from, source)
	if err != nil {
		return entry, err
	}
	m := pack.Manifest()
	assets, err := visualSoundpackAssets(m)
	if err != nil {
		return entry, err
	}
	root, err := os.OpenRoot(from)
	if err != nil {
		return entry, err
	}
	defer root.Close()
	for _, a := range assets {
		data, err := readPinnedSoundpackSample(root, a)
		if err != nil {
			return entry, err
		}
		if err := writeVisualFile(to, visualDir+"/"+a.Path, data); err != nil {
			return entry, err
		}
	}
	if err := writeVisualFile(to, pack.Path(), source); err != nil {
		return entry, err
	}
	return visualLibraryEntry(m, assets, Digest(source)), nil
}

// ListVisualSoundpacks reads the immutable map metadata without decoding
// audio. Damaged entries are counted so the library can show the rest.
func ListVisualSoundpacks(dir string) (VisualLibrary, error) {
	library := VisualLibrary{Entries: []VisualLibraryEntry{}, Removed: []VisualLibraryEntry{}}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return library, nil
	}
	if err != nil {
		return library, err
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), visualDir)
	if errors.Is(err, fs.ErrNotExist) {
		return library, nil
	}
	if err != nil {
		return library, err
	}
	packDetails := map[string]VisualLibraryDetails{}
	for _, file := range files {
		pin, ok := strings.CutPrefix(file.Name(), "manifest-")
		if !ok {
			continue
		}
		pin, ok = strings.CutSuffix(pin, ".json")
		if !ok || !visualHash(pin) {
			continue
		}
		entry, err := readVisualLibraryEntry(root, file, pin)
		if err != nil || !ValidName(entry.ID) {
			library.Unreadable++
			continue
		}
		if _, ok := packDetails[entry.ID]; !ok {
			details, err := readVisualLibraryDetails(root, entry.ID)
			if err != nil {
				library.Unreadable++
			}
			packDetails[entry.ID] = details
		}
		entry.VisualLibraryDetails = packDetails[entry.ID]
		removed, err := visualLibraryMarker(root, visualLibraryRemoval(pin))
		if err != nil {
			library.Unreadable++
			continue
		}
		if removed.IsZero() {
			library.Entries = append(library.Entries, entry)
		} else {
			entry.RemovedAt = &removed
			library.Removed = append(library.Removed, entry)
		}
	}
	sort.Slice(library.Entries, func(i, j int) bool {
		a, b := library.Entries[i], library.Entries[j]
		if cmp := strings.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)); cmp != 0 {
			return cmp < 0
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		if !a.SavedAt.Equal(b.SavedAt) {
			return a.SavedAt.After(b.SavedAt)
		}
		return a.SHA256 < b.SHA256
	})
	sort.Slice(library.Removed, func(i, j int) bool {
		a, b := library.Removed[i], library.Removed[j]
		if !a.RemovedAt.Equal(*b.RemovedAt) {
			return a.RemovedAt.After(*b.RemovedAt)
		}
		return a.SHA256 < b.SHA256
	})
	return library, nil
}

func readVisualLibraryEntry(root *os.Root, file fs.DirEntry, pin string) (VisualLibraryEntry, error) {
	var entry VisualLibraryEntry
	info, err := file.Info()
	if err != nil {
		return entry, err
	}
	if !info.Mode().IsRegular() {
		return entry, fmt.Errorf("soundpack manifest is not a regular file")
	}
	source, err := readVisualMapFile(root, visualPath(pin), pin)
	if err != nil {
		return entry, err
	}
	m, err := instrumentpack.DecodeManifest(source)
	if err != nil {
		return entry, err
	}
	assets, err := visualSoundpackAssets(m)
	if err != nil {
		return entry, err
	}
	entry = visualLibraryEntry(m, assets, pin)
	entry.SavedAt = info.ModTime().UTC()
	return entry, nil
}

func visualLibraryEntry(m Manifest, assets []Asset, pin string) VisualLibraryEntry {
	entry := VisualLibraryEntry{ID: m.ID, SHA256: pin, Description: m.Description, Zones: len(m.Zones), Samples: len(assets), KeyLow: -1, KeyHigh: -1}
	for _, a := range assets {
		entry.Bytes += a.Bytes
	}
	for _, zone := range m.Zones {
		if !zone.Release {
			if entry.KeyLow < 0 || zone.KeyLow < entry.KeyLow {
				entry.KeyLow = zone.KeyLow
			}
			entry.KeyHigh = max(entry.KeyHigh, zone.KeyHigh)
		}
	}
	return entry
}
