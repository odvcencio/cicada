package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/audioasset"
)

// A regular JSON placement uses an existing project WAV. For a generated
// print the private service receives the same fields in a small header and
// the WAV in the body. Its content address enters the request hash, so a
// retry cannot replace audio under an existing receipt.
func (s *studio) placeSongAudio(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "audio/wav" {
		s.admitStudioWrite("place-audio", s.placeAudioFile)(w, r)
		return
	}
	header := r.Header.Get("X-Cicada-Placement")
	if len(header) > 4096 {
		studioWriteRefusal(w, 400, "decode", "placement metadata too large")
		return
	}
	meta, err := base64.RawStdEncoding.DecodeString(header)
	var fields map[string]string
	if err != nil || json.Unmarshal(meta, &fields) != nil || fields == nil {
		studioWriteRefusal(w, 400, "decode", "missing or invalid placement metadata")
		return
	}
	for key := range fields {
		switch key {
		case "name", "track", "at", "revision", "source_revision", "generation", "request_id":
		default:
			studioWriteRefusal(w, 400, "decode", "unexpected placement field")
			return
		}
	}
	// A processed take is at most 64 MiB of samples plus a WAV header
	// and up to 1 MiB of recipe metadata.
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 66<<20))
	if err != nil {
		studioWriteRefusal(w, 400, "decode", "cannot read the generated WAV within 66 MiB")
		return
	}
	if _, _, err = audioasset.ReadRecipe(bytes.NewReader(data)); err != nil {
		studioWriteRefusal(w, 422, "intent_refused", err.Error())
		return
	}
	name := fmt.Sprintf("audio/prints/%x.wav", sha256.Sum256(data))
	fields["path"] = name
	metadata, err := json.Marshal(fields)
	if err != nil || len(metadata) > 4096 {
		studioWriteRefusal(w, 400, "decode", "invalid placement fields")
		return
	}
	request := r.Clone(r.Context())
	request.Header.Set("Content-Type", "application/json")
	request.Body = io.NopCloser(bytes.NewReader(metadata))
	request.ContentLength = int64(len(metadata))
	s.admitStudioWrite("place-audio", func(w http.ResponseWriter, r *http.Request) {
		rootPath, err := studioProjectRoot(s.path)
		if err != nil {
			studioWriteRefusal(w, 422, "intent_refused", err.Error())
			return
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			studioWriteRefusal(w, 500, "write", err.Error())
			return
		}
		defer root.Close()
		owned, err := installSongPrint(root, name, data)
		if err != nil {
			studioWriteRefusal(w, 422, "intent_refused", err.Error())
			return
		}
		s.placeAudioFile(w, r)
		// Leave immutable prints available for Undo/Redo and for recovery
		// after an ambiguous write. Only discard a new file on refusal.
		if rec, ok := w.(*studioCaptureWriter); ok && rec.status >= 400 && rec.status < 500 && owned != nil {
			if now, err := root.Lstat(name); err == nil && os.SameFile(owned, now) {
				_ = root.Remove(name)
			}
		}
	})(w, request)
}

// installSongPrint publishes complete bytes without overwriting any existing
// project file. A matching asset can safely serve multiple placements.
func installSongPrint(root *os.Root, name string, data []byte) (os.FileInfo, error) {
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	tmp := filepath.Join(dir, ".print-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer root.Remove(tmp)
	info, err := f.Stat()
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return nil, err
	}
	if err = root.Link(tmp, name); err == nil {
		return info, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	stat, err := root.Lstat(name)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != int64(len(data)) {
		return nil, fmt.Errorf("the existing print has different contents")
	}
	existing, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer existing.Close()
	hash, err := audioasset.SHA256(existing)
	if err != nil || name != "audio/prints/"+hash+".wav" {
		return nil, fmt.Errorf("the existing print has different contents")
	}
	return nil, nil
}
