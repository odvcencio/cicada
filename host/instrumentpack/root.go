package instrumentpack

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ResolvePackPath resolves manifestPath under assetRoot first, falling back
// to packRoot only when packRoot is set, differs from assetRoot and the
// manifest was not found under assetRoot. The manifest is opened through
// os.OpenRoot, so a symlink that escapes the root it was opened under is
// refused rather than followed — and such an escape never falls back, only a
// missing manifest does. It returns the root the manifest resolved under as a
// clean absolute path, that manifest's absolute path, and the manifest's
// SHA-256. When expectedSHA256 is set and differs from the computed digest
// it is a pin mismatch and an error names both hashes.
func ResolvePackPath(assetRoot, packRoot, manifestPath, expectedSHA256 string) (resolvedRoot, absManifest, sha256Hex string, err error) {
	if !ValidPath(manifestPath) {
		return "", "", "", fmt.Errorf("invalid pack manifest path %q", manifestPath)
	}
	if assetRoot == "" {
		assetRoot = "."
	}
	resolved := assetRoot
	sha, err := readManifestDigest(assetRoot, manifestPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) || packRoot == "" || cleanAbsPath(packRoot) == cleanAbsPath(assetRoot) {
			return "", "", "", err
		}
		sha, err = readManifestDigest(packRoot, manifestPath)
		if err != nil {
			return "", "", "", err
		}
		resolved = packRoot
	}
	if expectedSHA256 != "" && !strings.EqualFold(sha, expectedSHA256) {
		return "", "", "", fmt.Errorf("instrument manifest hash mismatch: SHA-256 pin mismatch for %s: got %s, want %s", manifestPath, sha, expectedSHA256)
	}
	rootAbs := cleanAbsPath(resolved)
	return rootAbs, filepath.Join(rootAbs, filepath.FromSlash(manifestPath)), sha, nil
}

// readManifestDigest reads manifestPath confined under root and returns its
// SHA-256 hex digest. A missing root or manifest wraps fs.ErrNotExist so the
// caller can tell a fallback case from a confinement or read refusal.
func readManifestDigest(root, manifestPath string) (string, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer r.Close()
	f, err := r.Open(manifestPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxManifestBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxManifestBytes {
		return "", fmt.Errorf("instrument manifest %s exceeds limit", manifestPath)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func cleanAbsPath(path string) string {
	if path == "" {
		return path
	}
	path = filepath.Clean(path)
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}
