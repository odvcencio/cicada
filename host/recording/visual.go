package recording

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/instrumentpack"
)

const visualDir = "packs/visual"

// VisualMapRequestLimit allows JSON to encode each code byte as a Unicode
// escape, with room for the audition key and velocity.
const VisualMapRequestLimit = 6*instrumentpack.MaxManifestBytes + 4096

func NewVisualMap(name string) Manifest {
	m := newManifest(name, "Visual Sampler")
	m.Assets, m.Zones = []Asset{}, []Zone{}
	return m
}

func visualPath(pin string) string { return visualDir + "/manifest-" + pin + ".json" }

func IsVisualMap(manifest, pin string) bool {
	return visualHash(pin) && manifest == visualPath(pin)
}

func visualHash(pin string) bool {
	hash, err := hex.DecodeString(pin)
	return err == nil && len(hash) == 32 && strings.ToLower(pin) == pin
}

// ImportVisualSample preserves the complete mono or stereo WAV. Sample data is
// shared by every revision of an instrument that uses it.
func ImportVisualSample(dir, name string, wav []byte) (Asset, error) {
	if len(wav) > MaxInputBytes {
		return Asset{}, fmt.Errorf("choose a WAV up to 64 MiB")
	}
	h, err := audioasset.ReadWAVHeader(bytes.NewReader(wav))
	if err != nil {
		return Asset{}, err
	}
	if h.Frames < 1 || h.Frames > MaxFrames || h.RateHz < 8000 || h.RateHz > 192000 {
		return Asset{}, fmt.Errorf("a sample needs audio at 8–192 kHz and at most %d frames", MaxFrames)
	}
	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
	if err != nil {
		return Asset{}, err
	}
	_, writeErr := writer.Write(wav)
	if err = writer.Close(); err != nil || writeErr != nil {
		return Asset{}, fmt.Errorf("compress sample: %v %v", writeErr, err)
	}
	pin, packed := Digest(wav), Digest(compressed.Bytes())
	var label strings.Builder
	for _, r := range strings.ToLower(strings.TrimSuffix(path.Base(name), path.Ext(name))) {
		if label.Len() >= 32 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			label.WriteRune(r)
		} else if label.Len() != 0 {
			label.WriteByte('_')
		}
	}
	stem := strings.Trim(label.String(), "_")
	if stem == "" {
		stem = "sample"
	}
	a := Asset{
		ID: stem + "__" + pin[:12], Path: "samples/" + packed + ".wav.gz",
		SHA256: packed, Bytes: int64(compressed.Len()), WAVSHA256: pin, WAVBytes: int64(len(wav)),
		Frames: int(h.Frames), Rate: h.RateHz, Channels: h.Channels, SourceSHA256: pin, License: "user recording",
	}
	if _, err := instrumentpack.DecodeAsset(a, compressed.Bytes()); err != nil {
		return Asset{}, err
	}
	return a, writeVisualFile(dir, visualDir+"/"+a.Path, compressed.Bytes())
}

func OpenVisualMap(dir string, source []byte) (*instrumentpack.Pack, error) {
	pack, err := instrumentpack.OpenDocument(dir, visualPath(Digest(source)), "", source)
	if err != nil {
		return nil, err
	}
	manifest := pack.Manifest()
	if !ValidName(manifest.ID) || manifest.Config.Voices < 1 || manifest.Config.Voices > 32 {
		return nil, fmt.Errorf("choose a lowercase sampler name and 1–32 voices")
	}
	for _, a := range manifest.Assets {
		if a.Path != "samples/"+a.SHA256+".wav.gz" || a.License != "user recording" {
			return nil, fmt.Errorf("sample %q must come from this project's Visual Sampler", a.ID)
		}
	}
	for i, a := range manifest.Zones {
		for j, b := range manifest.Zones[:i] {
			if a.Release != b.Release || a.KeyLow > b.KeyHigh || b.KeyLow > a.KeyHigh || a.VelocityLow > b.VelocityHigh || b.VelocityLow > a.VelocityHigh {
				continue
			}
			if a.Count > 1 && a.Count == b.Count && a.Group == b.Group && a.Layer == b.Layer && a.Position != b.Position &&
				a.KeyLow == b.KeyLow && a.KeyHigh == b.KeyHigh && a.VelocityLow == b.VelocityLow && a.VelocityHigh == b.VelocityHigh {
				continue
			}
			return nil, fmt.Errorf("zones %d and %d overlap; separate their keys or velocities", j+1, i+1)
		}
	}
	return pack, nil
}

// SaveVisualMap admits the map at supported rates before publishing its exact
// JSON. Older manifests remain usable by Undo and previous score revisions.
func SaveVisualMap(dir string, source []byte) (name, manifest, pin string, err error) {
	pack, err := prepareVisualMap(dir, source)
	if err != nil {
		return "", "", "", err
	}
	if err := writeVisualFile(dir, pack.Path(), source); err != nil {
		return "", "", "", err
	}
	return pack.Manifest().ID, pack.Path(), Digest(source), nil
}

func prepareVisualMap(dir string, source []byte) (*instrumentpack.Pack, error) {
	pack, err := OpenVisualMap(dir, source)
	if err != nil {
		return nil, err
	}
	prepared, err := pack.DecodeUnadmitted()
	if err != nil {
		return nil, err
	}
	for _, rate := range []int{44100, 48000, 96000} {
		if err := prepared.Admit(rate); err != nil {
			return nil, fmt.Errorf("sample map at %d Hz: %w", rate, err)
		}
	}
	return pack, nil
}

func ReadVisualMap(dir, manifest, pin string) ([]byte, error) {
	if !IsVisualMap(manifest, pin) {
		return nil, fmt.Errorf("choose a saved Visual Sampler instrument")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readVisualMapFile(root, manifest, pin)
}

func readVisualMapFile(root *os.Root, manifest, pin string) ([]byte, error) {
	f, err := root.Open(manifest)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	source, err := io.ReadAll(io.LimitReader(f, instrumentpack.MaxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(source) > instrumentpack.MaxManifestBytes || Digest(source) != pin {
		return nil, fmt.Errorf("saved sample map does not match its score pin")
	}
	return source, nil
}

func writeVisualFile(dir, dest string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	parent := path.Dir(dest)
	if err := root.MkdirAll(parent, 0755); err != nil {
		return err
	}
	tmp := path.Join(parent, ".sample-"+rand.Text())
	if err := root.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	defer root.Remove(tmp)
	if err := root.Link(tmp, dest); err != nil {
		if !os.IsExist(err) {
			return err
		}
		f, err := root.Open(dest)
		if err != nil {
			return err
		}
		defer f.Close()
		existing, err := io.ReadAll(io.LimitReader(f, int64(len(data))+1))
		if err != nil || !bytes.Equal(existing, data) {
			return fmt.Errorf("sample or map differs from the file already at its pin")
		}
	}
	return nil
}
