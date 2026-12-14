package render

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/internal/testpack"
	"m31labs.dev/cicada/notation"
)

// cicada04PackScore parses a one-bar score whose only voice is a pinned pack
// sampler, exactly as testpack spells it, with pin overridable for tamper cases.
func cicada04PackScore(t *testing.T, sampler string) *notation.Score {
	t.Helper()
	source := "cicada 2\ntempo 120\n" + sampler +
		"track lead sound {}\npattern melody notes steps=4 { c4 . e4 . }\nscene main { lead = melody }\nsong { main }\n"
	score, ds := notation.Parse([]byte(source))
	for _, d := range ds {
		if d.Severity == "error" {
			t.Fatalf("parse: %v", ds)
		}
	}
	return score
}

// cicada04PCM returns the decoded PCM bytes of the data chunk of a WAV.
func cicada04PCM(t *testing.T, wav []byte) []byte {
	t.Helper()
	for i := 12; i+8 <= len(wav); {
		size := int(binary.LittleEndian.Uint32(wav[i+4 : i+8]))
		if size < 0 || i+8+size > len(wav) {
			t.Fatalf("chunk %q at %d claims %d bytes in a %d-byte WAV", wav[i:i+4], i, size, len(wav))
		}
		if string(wav[i:i+4]) == "data" {
			return wav[i+8 : i+8+size]
		}
		i += 8 + size
		if size%2 == 1 {
			i++
		}
	}
	t.Fatal("no data chunk in WAV")
	return nil
}

func cicada04TamperedPin(pin string) string {
	tampered := strings.Repeat("0", 64)
	if tampered == pin {
		tampered = strings.Repeat("1", 64)
	}
	return tampered
}

// A pinned pack render must not depend on the process working directory:
// the same score rendered from two unrelated folders, with the project as
// the explicit asset and pack root, writes identical decoded PCM. A tampered
// SHA-256 pin is refused before any audio is written.
func TestPackRootRenderIdenticalPCMFromUnrelatedWorkingDirectories(t *testing.T) {
	projectDir := t.TempDir()
	pack := testpack.Write(t, projectDir, testpack.Options{})
	score := cicada04PackScore(t, pack.Sampler("sound", 2))
	opts := Options{SampleRate: 48000, Bits: 32, TailSec: .1, Block: 256, Bars: 1, AssetRoot: projectDir, PackRoot: projectDir}

	pcms := map[string][]byte{}
	for _, dir := range []string{t.TempDir(), t.TempDir()} {
		t.Run("cwd-"+filepath.Base(dir), func(t *testing.T) {
			t.Chdir(dir)
			var wav bytes.Buffer
			report, err := WAV(score, opts, &wav)
			if err != nil {
				t.Fatalf("render from %s: %v", dir, err)
			}
			if report.Peak == 0 {
				t.Fatal("the render of the pack is silent")
			}
			pcms[dir] = cicada04PCM(t, wav.Bytes())
		})
	}
	dirs := make([]string, 0, len(pcms))
	for dir := range pcms {
		dirs = append(dirs, dir)
	}
	if len(dirs) != 2 {
		t.Fatalf("rendered from %d working directories, want 2", len(dirs))
	}
	if !bytes.Equal(pcms[dirs[0]], pcms[dirs[1]]) {
		t.Fatalf("decoded PCM differs between %s and %s", dirs[0], dirs[1])
	}
	silent := true
	for _, b := range pcms[dirs[0]] {
		if b != 0 {
			silent = false
			break
		}
	}
	if silent {
		t.Fatal("decoded PCM is all zero")
	}

	t.Run("tampered pin refused", func(t *testing.T) {
		t.Chdir(t.TempDir())
		tampered := cicada04TamperedPin(pack.SHA256)
		sampler := fmt.Sprintf("sampler sound {\n  pack = %q\n  sha256 = %q\n  root = c4\n  voices = 2\n}\n", pack.Manifest, tampered)
		bad := cicada04PackScore(t, sampler)
		var wav bytes.Buffer
		if _, err := WAV(bad, opts, &wav); err == nil || !strings.Contains(err.Error(), "pin mismatch") {
			t.Fatalf("tampered pin render: err = %v, want a pin mismatch refusal", err)
		}
		if wav.Len() != 0 {
			t.Fatalf("tampered pin render wrote %d bytes before refusing", wav.Len())
		}
	})
}

// ResolvePackPath prefers the asset root, falls back to a distinct pack root
// only on a miss, checks the pin, and refuses a symlink escape even when the
// fallback root holds a good copy.
func TestResolvePackPathFallbackPinAndSymlinkRejection(t *testing.T) {
	projectDir := t.TempDir()
	pack := testpack.Write(t, projectDir, testpack.Options{})
	emptyDir := t.TempDir()

	t.Run("asset root hit", func(t *testing.T) {
		root, absManifest, sha, err := instrumentpack.ResolvePackPath(projectDir, emptyDir, pack.Manifest, pack.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		if root != cleanAbs(projectDir) {
			t.Fatalf("resolved root = %q, want %q", root, cleanAbs(projectDir))
		}
		if want := filepath.Join(cleanAbs(projectDir), filepath.FromSlash(pack.Manifest)); absManifest != want {
			t.Fatalf("abs manifest = %q, want %q", absManifest, want)
		}
		if sha != pack.SHA256 {
			t.Fatalf("sha = %q, want pinned %q", sha, pack.SHA256)
		}
	})

	t.Run("pack root fallback on miss", func(t *testing.T) {
		root, absManifest, sha, err := instrumentpack.ResolvePackPath(emptyDir, projectDir, pack.Manifest, pack.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		if root != cleanAbs(projectDir) {
			t.Fatalf("resolved root = %q, want pack root %q", root, cleanAbs(projectDir))
		}
		if want := filepath.Join(cleanAbs(projectDir), filepath.FromSlash(pack.Manifest)); absManifest != want {
			t.Fatalf("abs manifest = %q, want %q", absManifest, want)
		}
		if sha != pack.SHA256 {
			t.Fatalf("sha = %q, want pinned %q", sha, pack.SHA256)
		}
	})

	t.Run("pin mismatch", func(t *testing.T) {
		tampered := cicada04TamperedPin(pack.SHA256)
		_, _, _, err := instrumentpack.ResolvePackPath(projectDir, "", pack.Manifest, tampered)
		if err == nil || !strings.Contains(err.Error(), "pin mismatch") || !strings.Contains(err.Error(), pack.SHA256) {
			t.Fatalf("tampered pin: err = %v, want a pin mismatch naming the real hash", err)
		}
	})

	t.Run("missing from both roots", func(t *testing.T) {
		if _, _, _, err := instrumentpack.ResolvePackPath(emptyDir, t.TempDir(), pack.Manifest, ""); err == nil {
			t.Fatal("a manifest missing from both roots resolved")
		}
	})

	t.Run("symlink escape refused without fallback", func(t *testing.T) {
		outside := t.TempDir()
		outsideManifest := filepath.Join(outside, "manifest.json")
		if err := os.WriteFile(outsideManifest, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		root := t.TempDir()
		linkDir := filepath.Join(root, filepath.FromSlash(filepath.Dir(pack.Manifest)))
		if err := os.MkdirAll(linkDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideManifest, filepath.Join(linkDir, "manifest.json")); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		// The pack root holds the real, pinned manifest, but an escape under
		// the asset root is a refusal, not a miss to fall back on.
		if _, _, _, err := instrumentpack.ResolvePackPath(root, projectDir, pack.Manifest, ""); err == nil {
			t.Fatal("a symlink escaping the asset root resolved")
		}
		if _, _, _, err := instrumentpack.ResolvePackPath(root, "", pack.Manifest, ""); err == nil {
			t.Fatal("a symlink escaping the asset root resolved with no fallback")
		}
	})
}

// Stems record who built the set and which pinned packs it used.
func TestStemsRecordBuildAndPackProvenance(t *testing.T) {
	projectDir := t.TempDir()
	pack := testpack.Write(t, projectDir, testpack.Options{})
	score := cicada04PackScore(t, pack.Sampler("sound", 2))
	opts := Options{SampleRate: 48000, Bits: 32, TailSec: .05, Block: 256, Bars: 1, AssetRoot: projectDir, PackRoot: projectDir}

	// The score-level record the manifest is populated from.
	if packs := PackProvenanceFor(score, opts); len(packs) != 1 || packs[0].ManifestSHA256 != pack.SHA256 {
		t.Fatalf("PackProvenanceFor = %+v, want one pack pinned %s", packs, pack.SHA256)
	}
	if prov := BuildProvenanceFor(opts); prov.AssetRoot != cleanAbs(projectDir) || prov.PackRoot != cleanAbs(projectDir) || prov.RootSource != "asset_root" {
		t.Fatalf("BuildProvenanceFor = %+v", prov)
	}

	dir := filepath.Join(t.TempDir(), "stems")
	if _, err := Stems(score, opts, dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest stemManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("manifest: %v\n%s", err, data)
	}
	if manifest.Provenance == nil {
		t.Fatalf("manifest has no provenance: %s", data)
	}
	prov := manifest.Provenance
	if prov.AssetRoot != cleanAbs(projectDir) || prov.PackRoot != cleanAbs(projectDir) || prov.RootSource != "asset_root" {
		t.Fatalf("manifest provenance = %+v, want roots %q/%q from asset_root", prov, cleanAbs(projectDir), cleanAbs(projectDir))
	}
	if len(manifest.Packs) != 1 {
		t.Fatalf("manifest packs = %+v, want one pack", manifest.Packs)
	}
	entry := manifest.Packs[0]
	if entry.Sampler != "sound" || entry.Manifest != pack.Manifest || entry.ManifestSHA256 != pack.SHA256 {
		t.Fatalf("manifest pack = %+v, want sound %s pinned %s", entry, pack.Manifest, pack.SHA256)
	}
	if entry.ResolvedRoot != cleanAbs(projectDir) {
		t.Fatalf("manifest pack resolved root = %q, want %q", entry.ResolvedRoot, cleanAbs(projectDir))
	}
	if entry.License != "CC0-1.0" || entry.SourceURL != "https://example.org/take0.wav" {
		t.Fatalf("manifest pack licence/source = %+v", entry)
	}
}
