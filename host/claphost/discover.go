package claphost

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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

// DefaultSearchDirs searches the native user and system plugin directories.
func DefaultSearchDirs() []string {
	var dirs []string
	home, _ := os.UserHomeDir()
	for _, format := range []string{"VST3", "CLAP"} {
		for _, d := range filepath.SplitList(os.Getenv(format + "_PATH")) {
			if dir := strings.TrimSpace(d); dir != "" {
				dirs = append(dirs, dir)
			}
		}
		switch runtime.GOOS {
		case "darwin":
			if home != "" {
				dirs = append(dirs, filepath.Join(home, "Library", "Audio", "Plug-Ins", format))
			}
			dirs = append(dirs, filepath.Join("/Library/Audio/Plug-Ins", format))
		case "windows":
			if base := os.Getenv("LOCALAPPDATA"); base != "" {
				dirs = append(dirs, filepath.Join(base, "Programs", "Common", format))
			}
			if base := os.Getenv("CommonProgramFiles"); base != "" {
				dirs = append(dirs, filepath.Join(base, format))
			}
		default:
			folder := strings.ToLower(format)
			if home != "" {
				dirs = append(dirs, filepath.Join(home, "."+folder))
			}
			dirs = append(dirs, filepath.Join("/usr/lib", folder), filepath.Join("/usr/local/lib", folder))
			if windowsWorker() != "" {
				dirs = append(dirs, filepath.Join("/mnt/c/Program Files/Common Files", format))
			}
		}
	}
	if runtime.GOOS == "darwin" {
		if home != "" {
			dirs = append(dirs, filepath.Join(home, "Library", "Audio", "Plug-Ins", "Components"))
		}
		// Other directories under /System/Library/Components contain codecs,
		// menu extras and services that are not audio plugins.
		dirs = append(dirs, "/Library/Audio/Plug-Ins/Components",
			"/System/Library/Components/CoreAudio.component", "/System/Library/Components/AudioDSP.component")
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
	return DiscoverMatching("", dirs...)
}

// DiscoverMatching filters by case-insensitive module name before hashing
// any binary, keeping narrow queries cheap on large plugin installations.
func DiscoverMatching(query string, dirs ...string) ([]DiscoveredPlugin, error) {
	query = strings.ToLower(strings.TrimSpace(query))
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
			unit := runtime.GOOS == "darwin" && ext == ".component"
			if len(name) == len(ext) || (ext != ".clap" && ext != ".vst3" && !unit) {
				return nil
			}
			if !strings.Contains(strings.ToLower(name[:len(name)-len(ext)]), query) {
				if d.IsDir() {
					return filepath.SkipDir
				}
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
			if !unit && stat.Mode().IsRegular() {
				addDiscovered(&plugins, seen, name, path, "")
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("scan plugin directory %s: %w", dir, err)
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
		Format: pluginFormat(rawName),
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

// ModuleIdentity returns the catalog name and format for a resolved binary,
// including a binary inside a platform-specific bundle.
func ModuleIdentity(binary string) (name, format string) {
	for path := binary; ; path = filepath.Dir(path) {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".component", ".clap", ".vst3":
			base := filepath.Base(path)
			return strings.TrimSuffix(base, filepath.Ext(base)), pluginFormat(path)
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	base := filepath.Base(binary)
	return strings.TrimSuffix(base, filepath.Ext(base)), pluginFormat(binary)
}

func pluginFormat(binary string) string {
	dir := filepath.Dir(binary)
	if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
		binary = filepath.Dir(filepath.Dir(dir))
	}
	switch strings.ToLower(filepath.Ext(binary)) {
	case ".component":
		return "au"
	case ".vst3", ".so":
		return "vst3"
	}
	return "clap"
}

func regularBinary(path string) (string, bool) {
	info, err := os.Stat(path)
	return path, err == nil && info.Mode().IsRegular()
}

func resolveBundleBinary(bundleDir string) (string, bool) {
	ext := filepath.Ext(bundleDir)
	stem := strings.TrimSuffix(filepath.Base(bundleDir), ext)
	if stem == "" {
		return "", false
	}
	switch strings.ToLower(ext) {
	case ".vst3":
		switch runtime.GOOS {
		case "windows":
			return windowsBundleBinary(bundleDir, stem)
		case "linux":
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
			if path, ok := regularBinary(filepath.Join(bundleDir, "Contents", arch+"-linux", stem+".so")); ok {
				return path, true
			}
			if windowsWorker() != "" {
				return windowsBundleBinary(bundleDir, stem)
			}
			return "", false
		case "darwin":
		default:
			return "", false
		}
	case ".component":
		if runtime.GOOS != "darwin" {
			return "", false
		}
	case ".clap":
	default:
		return "", false
	}
	dir := filepath.Join(bundleDir, "Contents", "MacOS")
	// Prefer the conventional name. Some vendors give the executable a
	// different name. Never pick an arbitrary helper from Contents/MacOS.
	if path, ok := regularBinary(filepath.Join(dir, stem)); ok {
		return path, true
	}
	if runtime.GOOS == "darwin" {
		plist := filepath.Join(bundleDir, "Contents", "Info.plist")
		out, err := exec.Command("/usr/bin/plutil", "-extract", "CFBundleExecutable", "raw", "-o", "-", "--", plist).Output()
		name := strings.TrimSpace(string(out))
		if err == nil && name != "" && filepath.Base(name) == name && name != "." && name != ".." {
			return regularBinary(filepath.Join(dir, name))
		}
	}
	return "", false
}

func windowsBundleBinary(bundle, stem string) (string, bool) {
	arch := map[string]string{"amd64": "x86_64", "arm64": "arm64", "386": "x86"}[runtime.GOARCH]
	if arch == "" {
		return "", false
	}
	return regularBinary(filepath.Join(bundle, "Contents", arch+"-win", stem+".vst3"))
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
