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

// DiscoveredPlugin identifies the binary that will run in the worker. A bundle
// may contain presets and binaries for other platforms. Only Path is hashed.
type DiscoveredPlugin struct {
	Format string `json:"format"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Bundle string `json:"bundle,omitempty"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// DefaultSearchDirs includes Linux VST3 paths alongside the CLAP locations.
func DefaultSearchDirs() []string {
	var dirs []string
	if runtime.GOOS == "linux" {
		dirs = append(dirs, filepath.SplitList(os.Getenv("VST3_PATH"))...)
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dirs = append(dirs, filepath.Join(home, ".vst3"))
		}
		dirs = append(dirs, "/usr/lib/vst3", "/usr/local/lib/vst3")
	}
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

// Discover scans standard plugin paths plus any extraDirs, returning
// sorted plugin files with their SHA-256 digests. Non-existent directories are skipped.
func Discover(extraDirs ...string) ([]DiscoveredPlugin, error) {
	dirs := append(DefaultSearchDirs(), extraDirs...)
	return DiscoverInDirs(dirs...)
}

// DiscoverInDirs scans only the given directories for plugins and returns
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
			ext := strings.ToLower(filepath.Ext(name))
			// The search roots ~/.clap and ~/.vst3 are directories, not bundles.
			if len(name) == len(ext) || (ext != ".clap" && ext != ".vst3") {
				return nil
			}
			stat, err := os.Stat(path)
			if err != nil {
				return nil
			}
			if stat.IsDir() {
				if binaryPath, ok := resolveBundleBinary(path); ok {
					addDiscovered(&plugins, seen, name, binaryPath, path)
				}
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if stat.Mode().IsRegular() && (ext == ".clap" || runtime.GOOS == "linux") {
				addDiscovered(&plugins, seen, name, path, "")
			}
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
		Format: strings.ToLower(filepath.Ext(rawName)[1:]),
		Name:   base,
		Path:   abs,
		Bundle: bundle,
		SHA256: digest,
		Size:   size,
	})
}

// ResolvePluginPath accepts either a catalog path or a user-entered bundle.
// Always pass the same binary to the hasher, inspector and live/offline workers.
func ResolvePluginPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("read plugin: %w", err)
	}
	if info.Mode().IsRegular() {
		return abs, nil
	}
	if info.IsDir() {
		if binary, found := resolveBundleBinary(abs); found {
			return binary, nil
		}
	}
	return "", fmt.Errorf("no compatible plugin binary in %s for %s/%s", abs, runtime.GOOS, runtime.GOARCH)
}

func pluginFormat(binary string) string {
	if ext := strings.ToLower(filepath.Ext(binary)); ext == ".vst3" || ext == ".so" {
		return "vst3"
	}
	return "clap"
}

func resolveBundleBinary(bundleDir string) (string, bool) {
	stem := strings.TrimSuffix(filepath.Base(bundleDir), filepath.Ext(bundleDir))
	switch strings.ToLower(filepath.Ext(bundleDir)) {
	case ".vst3":
		if runtime.GOOS != "linux" || stem == "" {
			return "", false
		}
		arch := runtime.GOARCH
		switch arch {
		case "amd64":
			arch = "x86_64"
		case "arm64":
			arch = "aarch64"
		case "386":
			arch = "i386"
		case "arm":
			arch = "armv7l"
		}
		// Never fall back to a helper library or another architecture.
		path := filepath.Join(bundleDir, "Contents", arch+"-linux", stem+".so")
		st, err := os.Stat(path)
		return path, err == nil && st.Mode().IsRegular()
	case ".clap":
	default:
		return "", false
	}
	macOSDir := filepath.Join(bundleDir, "Contents", "MacOS")
	entries, err := os.ReadDir(macOSDir)
	if err != nil {
		return "", false
	}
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
