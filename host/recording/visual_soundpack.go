package recording

import (
	"archive/zip"
	"fmt"
	"io"
	"os"

	"m31labs.dev/cicada/host/instrumentpack"
)

const maxVisualSampleBytes = MaxInputBytes + (1 << 20) // gzip overhead
const visualSoundpackMap = "manifest.json"
const VisualSoundpackSuffix = ".cicada-pack.zip"

// VisualSoundpackLimit also leaves room for the ZIP headers and manifest.
const VisualSoundpackLimit = instrumentpack.MaxPCMBytes + instrumentpack.MaxManifestBytes + (4 << 20)

func visualSoundpackAssets(m Manifest) ([]Asset, error) {
	seen := map[string]bool{}
	var total int64
	var unique []Asset
	for _, a := range m.Assets {
		if a.Bytes < 1 || a.Bytes > maxVisualSampleBytes || a.WAVBytes < 44 || a.WAVBytes > MaxInputBytes {
			return nil, fmt.Errorf("soundpack sample %q exceeds the WAV size limit", a.ID)
		}
		if !seen[a.Path] {
			seen[a.Path] = true
			unique = append(unique, a)
			total += a.Bytes
		}
	}
	if total > instrumentpack.MaxPCMBytes {
		return nil, fmt.Errorf("soundpacks can contain up to 256 MiB of compressed samples")
	}
	return unique, nil
}

// WriteVisualSoundpack writes the exact map and its pinned recordings once
// each. A soundpack contains no score, takes, or machine-specific paths.
func WriteVisualSoundpack(w io.Writer, dir string, source []byte) (string, error) {
	pack, err := prepareVisualMap(dir, source)
	if err != nil {
		return "", err
	}
	m := pack.Manifest()
	assets, err := visualSoundpackAssets(m)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	z := zip.NewWriter(w)
	add := func(path string, data []byte) error {
		f, err := z.CreateHeader(&zip.FileHeader{Name: path, Method: zip.Store})
		if err == nil {
			_, err = f.Write(data)
		}
		return err
	}
	if err := add(visualSoundpackMap, source); err != nil {
		return "", err
	}
	for _, a := range assets {
		data, err := readPinnedSoundpackSample(root, a)
		if err != nil {
			return "", err
		}
		if err := add(a.Path, data); err != nil {
			return "", err
		}
	}
	return m.ID + VisualSoundpackSuffix, z.Close()
}

// ImportVisualSoundpack validates the complete archive outside the project,
// then publishes its content-addressed samples and manifest. Installing the
// returned pin in the score is a separate revision-checked edit.
func ImportVisualSoundpack(dir string, input io.ReaderAt, size int64) (name, manifest, pin string, err error) {
	if size < 1 || size > VisualSoundpackLimit {
		return "", "", "", fmt.Errorf("choose a Cicada soundpack up to %d MiB", VisualSoundpackLimit>>20)
	}
	z, err := zip.NewReader(input, size)
	if err != nil {
		return "", "", "", fmt.Errorf("choose a readable Cicada soundpack ZIP: %w", err)
	}
	files := make(map[string]*zip.File, len(z.File))
	for _, file := range z.File {
		if !file.Mode().IsRegular() || files[file.Name] != nil || !instrumentpack.ValidPath(file.Name) {
			return "", "", "", fmt.Errorf("invalid or duplicate soundpack entry %q", file.Name)
		}
		files[file.Name] = file
	}
	source, err := readVisualSoundpackEntry(files[visualSoundpackMap], instrumentpack.MaxManifestBytes)
	if err != nil {
		return "", "", "", fmt.Errorf("soundpack manifest: %w", err)
	}
	pack, err := OpenVisualMap(dir, source)
	if err != nil {
		return "", "", "", err
	}
	m := pack.Manifest()
	assets, err := visualSoundpackAssets(m)
	if err != nil {
		return "", "", "", err
	}
	if len(files) != len(assets)+1 {
		return "", "", "", fmt.Errorf("the soundpack must contain its manifest and exactly the listed recordings")
	}
	stage, err := os.MkdirTemp("", "cicada-soundpack-")
	if err != nil {
		return "", "", "", err
	}
	defer os.RemoveAll(stage)
	for _, a := range assets {
		data, err := readVisualSoundpackEntry(files[a.Path], a.Bytes)
		if err != nil {
			return "", "", "", fmt.Errorf("recording %q: %w", a.ID, err)
		}
		if err := writeVisualFile(stage, visualDir+"/"+a.Path, data); err != nil {
			return "", "", "", err
		}
	}
	entry, err := CopyVisualSoundpack(stage, dir, source)
	if err != nil {
		return "", "", "", err
	}
	return entry.ID, pack.Path(), entry.SHA256, nil
}

func readPinnedSoundpackSample(root *os.Root, a Asset) ([]byte, error) {
	f, err := root.Open(visualDir + "/" + a.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, a.Bytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != a.Bytes || Digest(data) != a.SHA256 {
		return nil, fmt.Errorf("recording %q does not match its hash and size", a.ID)
	}
	return data, nil
}

func readVisualSoundpackEntry(file *zip.File, limit int64) ([]byte, error) {
	if file == nil || file.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("missing or oversized entry")
	}
	r, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && (int64(len(data)) > limit || uint64(len(data)) != file.UncompressedSize64) {
		err = fmt.Errorf("invalid entry size")
	}
	return data, err
}
