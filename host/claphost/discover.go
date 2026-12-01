package claphost

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// DiscoveredPlugin describes one CLAP plugin file or macOS bundle found on disk.
type DiscoveredPlugin struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Bundle string `json:"bundle,omitempty"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// DefaultSearchDirs returns the standard cross-platform CLAP plugin search directories.
func DefaultSearchDirs() []string {
	var dirs []string
	if env := os.Getenv("CLAP_PATH"); env != "" {
		for _, dir := range filepath.SplitList(env) {
			if dir = strings.TrimSpace(dir); dir != "" {
				dirs = append(dirs, dir)
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".clap"),
			filepath.Join(home, "Library", "Audio", "Plug-Ins", "CLAP"),
		)
	}
	dirs = append(dirs,
		"/usr/lib/clap",
		"/usr/local/lib/clap",
		"/Library/Audio/Plug-Ins/CLAP",
	)
	for _, envName := range []string{"COMMONPROGRAMFILES", "CommonProgramFiles"} {
		if base := os.Getenv(envName); base != "" {
			dirs = append(dirs, filepath.Join(base, "CLAP"))
		}
	}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		dirs = append(dirs, filepath.Join(localAppData, "Programs", "Common", "CLAP"))
	}
	return dedupeDirs(dirs)
}

// Discover scans standard cross-platform CLAP paths plus any extraDirs, returning
// sorted plugin files with their SHA-256 digests. Non-existent directories are skipped.
func Discover(extraDirs ...string) ([]DiscoveredPlugin, error) {
	dirs := append(DefaultSearchDirs(), extraDirs...)
	return DiscoverInDirs(dirs...)
}

// DiscoverInDirs scans only the given directories for CLAP plugins and returns
// sorted results with SHA-256 digests. Non-existent directories are skipped.
func DiscoverInDirs(dirs ...string) ([]DiscoveredPlugin, error) {
	dirs = dedupeDirs(dirs)
	seen := make(map[string]bool)
	plugins := make([]DiscoveredPlugin, 0)

	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if strings.EqualFold(filepath.Ext(name), ".clap") {
					if binaryPath, ok := resolveBundleBinary(path); ok {
						addDiscovered(&plugins, seen, name, binaryPath, path)
					}
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.EqualFold(filepath.Ext(name), ".clap") {
				return nil
			}
			// Follow symlinks safely when checking for a regular file.
			stat, err := os.Stat(path)
			if err != nil || !stat.Mode().IsRegular() {
				return nil
			}
			addDiscovered(&plugins, seen, name, path, "")
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("scan CLAP directory %s: %w", dir, err)
		}
	}

	sort.Slice(plugins, func(i, j int) bool {
		if plugins[i].Path != plugins[j].Path {
			return plugins[i].Path < plugins[j].Path
		}
		return plugins[i].Name < plugins[j].Name
	})
	return plugins, nil
}

func addDiscovered(dst *[]DiscoveredPlugin, seen map[string]bool, rawName, filePath, bundlePath string) {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		abs = filepath.Clean(filePath)
	}
	if seen[abs] {
		return
	}
	digest, size, err := fileDigestAndSize(abs)
	if err != nil {
		return
	}
	seen[abs] = true
	base := strings.TrimSuffix(rawName, filepath.Ext(rawName))
	var bundle string
	if bundlePath != "" {
		if absBundle, err := filepath.Abs(bundlePath); err == nil {
			bundle = absBundle
		} else {
			bundle = filepath.Clean(bundlePath)
		}
	}
	*dst = append(*dst, DiscoveredPlugin{
		Name:   base,
		Path:   abs,
		Bundle: bundle,
		SHA256: digest,
		Size:   size,
	})
}

func resolveBundleBinary(bundleDir string) (string, bool) {
	macOSDir := filepath.Join(bundleDir, "Contents", "MacOS")
	entries, err := os.ReadDir(macOSDir)
	if err != nil {
		// Linux/Windows directories named *.clap can also hold the binary directly if structured as a bundle.
		if runtime.GOOS == "darwin" {
			return "", false
		}
		return "", false
	}
	stem := strings.TrimSuffix(filepath.Base(bundleDir), filepath.Ext(bundleDir))
	preferred := filepath.Join(macOSDir, stem)
	if st, err := os.Stat(preferred); err == nil && st.Mode().IsRegular() {
		return preferred, true
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		candidate := filepath.Join(macOSDir, entry.Name())
		if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() {
			return candidate, true
		}
	}
	return "", false
}

func dedupeDirs(dirs []string) []string {
	seen := make(map[string]bool, len(dirs))
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		clean := filepath.Clean(dir)
		if abs, err := filepath.Abs(clean); err == nil {
			clean = abs
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}
