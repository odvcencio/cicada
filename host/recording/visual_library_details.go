package recording

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"m31labs.dev/cicada/host/instrumentpack"
)

const visualLibraryCatalog = "catalog"
const VisualLibraryChangeVersion = 1

var ErrVisualLibraryRemoved = errors.New("this version was removed from Saved soundpacks")

type VisualLibraryDetails struct {
	DisplayName string   `json:"display_name"`
	Tags        []string `json:"tags"`
	Favorite    bool     `json:"favorite"`
}

// VisualLibraryChange sets one field at a time. Separate files let an edit
// to one field preserve other edits made in another Studio process.
type VisualLibraryChange struct {
	Version     int       `json:"version"`
	SHA256      string    `json:"sha256"`
	DisplayName *string   `json:"display_name,omitempty"`
	Tags        *[]string `json:"tags,omitempty"`
	Favorite    *bool     `json:"favorite,omitempty"`
	Removed     *bool     `json:"removed,omitempty"`
}

func visualLibraryPackDetails(id string) string {
	return visualLibraryCatalog + "/packs/" + id
}

func visualLibraryRemoval(pin string) string {
	return visualLibraryCatalog + "/removed/" + pin
}

// VisibleVisualSoundpackManifest admits a version for a new library preview
// or load. Songs resolve their own manifests without consulting the library.
func VisibleVisualSoundpackManifest(dir, pin string) (string, error) {
	manifest, err := VisualSoundpackManifest(pin)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := requireVisibleLibraryVersion(root, pin); err != nil {
		return "", err
	}
	return manifest, nil
}

func requireVisibleLibraryVersion(root *os.Root, pin string) error {
	removed, err := visualLibraryMarker(root, visualLibraryRemoval(pin))
	if err != nil {
		return err
	}
	if !removed.IsZero() {
		return ErrVisualLibraryRemoved
	}
	return nil
}

// UpdateVisualLibrary edits the profile catalog only. Removal keeps the
// library's immutable manifest and recordings available for recovery.
func UpdateVisualLibrary(dir string, change VisualLibraryChange) error {
	if change.Version != VisualLibraryChangeVersion {
		return fmt.Errorf("send soundpack library change version %d", VisualLibraryChangeVersion)
	}
	fields := 0
	for _, updating := range []bool{change.DisplayName != nil, change.Tags != nil, change.Favorite != nil, change.Removed != nil} {
		if updating {
			fields++
		}
	}
	if fields != 1 {
		return fmt.Errorf("choose one soundpack library change")
	}
	manifest, err := VisualSoundpackManifest(change.SHA256)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	source, err := readVisualMapFile(root, manifest, change.SHA256)
	if err != nil {
		return err
	}
	if change.Removed != nil {
		return setVisualLibraryMarker(root, visualLibraryRemoval(change.SHA256), *change.Removed)
	}
	if err := requireVisibleLibraryVersion(root, change.SHA256); err != nil {
		return err
	}
	m, err := instrumentpack.DecodeManifest(source)
	if err != nil {
		return err
	}
	if !ValidName(m.ID) {
		return fmt.Errorf("invalid saved soundpack ID")
	}
	base := visualLibraryPackDetails(m.ID)
	switch {
	case change.DisplayName != nil:
		name := strings.TrimSpace(*change.DisplayName)
		if !validVisualLibraryText(name, 64) {
			return fmt.Errorf("enter a display name with 1–64 printable characters")
		}
		return writeVisualLibraryDetail(root, base+"/name", []byte(name))
	case change.Tags != nil:
		tags, err := normalizeVisualLibraryTags(*change.Tags)
		if err != nil {
			return err
		}
		data, err := json.Marshal(tags)
		if err != nil {
			return err
		}
		return writeVisualLibraryDetail(root, base+"/tags.json", data)
	default:
		return setVisualLibraryMarker(root, base+"/favorite", *change.Favorite)
	}
}

func validVisualLibraryText(text string, limit int) bool {
	if text == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > limit {
		return false
	}
	for _, ch := range text {
		if !unicode.IsPrint(ch) {
			return false
		}
	}
	return true
}

func normalizeVisualLibraryTags(input []string) ([]string, error) {
	tags := []string{}
	seen := map[string]bool{}
	for _, tag := range input {
		tag = strings.TrimSpace(tag)
		key := strings.ToLower(tag)
		if tag == "" || seen[key] {
			continue
		}
		if len(tags) == 12 || !validVisualLibraryText(tag, 24) || strings.ContainsRune(tag, ',') {
			return nil, fmt.Errorf("use up to 12 tags of 1–24 characters each")
		}
		seen[key] = true
		tags = append(tags, tag)
	}
	return tags, nil
}

func visualLibraryMarker(root *os.Root, relative string) (time.Time, error) {
	info, err := root.Stat(relative)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	if !info.Mode().IsRegular() {
		return time.Time{}, fmt.Errorf("invalid soundpack catalog marker")
	}
	return info.ModTime().UTC(), nil
}

func setVisualLibraryMarker(root *os.Root, relative string, set bool) error {
	if !set {
		err := root.Remove(relative)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := root.MkdirAll(path.Dir(relative), 0700); err != nil {
		return err
	}
	f, err := root.OpenFile(relative, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func readVisualLibraryDetail(root *os.Root, relative string) ([]byte, error) {
	f, err := root.Open(relative)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 4096
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && len(data) > limit {
		err = fmt.Errorf("soundpack catalog detail exceeds its limit")
	}
	return data, err
}

func readVisualLibraryDetails(root *os.Root, id string) (VisualLibraryDetails, error) {
	details := VisualLibraryDetails{DisplayName: strings.ReplaceAll(id, "_", " "), Tags: []string{}}
	base := visualLibraryPackDetails(id)
	name, err := readVisualLibraryDetail(root, base+"/name")
	if err != nil {
		return details, err
	}
	if len(name) != 0 && validVisualLibraryText(string(name), 64) {
		details.DisplayName = string(name)
	}
	data, err := readVisualLibraryDetail(root, base+"/tags.json")
	if err != nil {
		return details, err
	}
	if len(data) != 0 {
		var tags []string
		if err := json.Unmarshal(data, &tags); err != nil {
			return details, err
		}
		details.Tags, err = normalizeVisualLibraryTags(tags)
		if err != nil {
			return details, err
		}
	}
	favorite, err := visualLibraryMarker(root, base+"/favorite")
	details.Favorite = !favorite.IsZero()
	return details, err
}

func writeVisualLibraryDetail(root *os.Root, relative string, data []byte) error {
	if err := root.MkdirAll(path.Dir(relative), 0700); err != nil {
		return err
	}
	tmp := relative + "." + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, relative)
}
