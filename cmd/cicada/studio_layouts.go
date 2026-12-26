package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"m31labs.dev/cicada/host/studiolayout"
)

func (s *studio) studioLayouts(w http.ResponseWriter, r *http.Request) {
	profile, err := studioProfileDir()
	if err != nil {
		studioJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	dir := filepath.Join(profile, "studio-layouts")
	if r.Method == http.MethodGet {
		library, err := readStudioLayouts(dir)
		if err != nil {
			studioJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		studioJSON(w, http.StatusOK, library)
		return
	}
	if !studioSameOrigin(r) {
		studioJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin layout requests are not allowed"})
		return
	}
	var request studiolayout.Save
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if err := d.Decode(&request); err != nil || d.Decode(new(any)) != io.EOF {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "send one desktop layout"})
		return
	}
	entry, err := request.Entry()
	if err != nil {
		studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	err = writeStudioLayout(dir, entry, request.Replace)
	switch {
	case errors.Is(err, os.ErrExist):
		studioJSON(w, http.StatusConflict, map[string]string{"error": "A layout with this name already exists. Choose another name or update the saved layout."})
	case errors.Is(err, os.ErrNotExist) && request.Replace:
		studioJSON(w, http.StatusNotFound, map[string]string{"error": "This saved layout is missing."})
	case err != nil:
		studioJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	default:
		studioJSON(w, http.StatusOK, entry)
	}
}

func readStudioLayouts(dir string) (studiolayout.Library, error) {
	library := studiolayout.Library{Version: studiolayout.Version, Entries: []studiolayout.Entry{}}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return library, nil
	}
	if err != nil {
		return library, err
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		var save studiolayout.Save
		if err != nil || json.Unmarshal(data, &save) != nil {
			library.Unreadable++
			continue
		}
		entry, err := save.Entry()
		if err != nil || file.Name() != entry.ID+".json" {
			library.Unreadable++
			continue
		}
		library.Entries = append(library.Entries, entry)
	}
	slices.SortFunc(library.Entries, func(a, b studiolayout.Entry) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return library, nil
}

func writeStudioLayout(dir string, entry studiolayout.Entry, replace bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dest := filepath.Join(dir, entry.ID+".json")
	if replace {
		if _, err := os.Stat(dest); err != nil {
			return err
		}
	}
	file, err := os.CreateTemp(dir, ".layout-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(studiolayout.Save{Version: studiolayout.Version, Name: entry.Name, Layout: entry.Layout})
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("save desktop layout: %w", err)
	}
	if replace {
		return replaceLayoutFile(file.Name(), dest)
	}
	// Publish the complete record only if this name does not already exist.
	return os.Link(file.Name(), dest)
}
