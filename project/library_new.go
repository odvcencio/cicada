package project

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"m31labs.dev/cicada/edition"
	"m31labs.dev/cicada/internal/filetarget"
)

// NewLibrary creates a complete scaffold without replacing an existing path.
func NewLibrary(name, dir string) error {
	return NewLibraryFrom(name, dir, "")
}

// NewLibraryFrom makes an independent, editable copy of a bundled library.
// An empty template selects the starter instrument.
func NewLibraryFrom(name, dir, template string) error {
	if !edition.ValidLibraryPath(name) || name == "std" || strings.HasPrefix(name, "std/") {
		return fmt.Errorf("CICADA-LIB-PATH: expected a non-std library path")
	}
	files := map[string]string{
		"cicada.mod":  fmt.Sprintf("library %s\ncicada 2\nsource \"main.cicada\"\nlicense \"UNLICENSED\"\nauthor \"Library authors\"\n", name),
		"main.cicada": "// Replace this instrument with your own declarations.\ninstrument tone { voice mono { out = sine(pitch) * env(gate,90ms) } }\n",
	}
	if template != "" {
		if !strings.HasPrefix(template, "std/") || !edition.ValidLibraryPath(template) {
			return fmt.Errorf("CICADA-LIB-PATH: --from requires a built-in std/ library")
		}
		sub, err := fs.Sub(standardLibraries, template)
		if err != nil {
			return err
		}
		lib, err := readLibrary(template, "std", template, sub, nil)
		if err != nil {
			return fmt.Errorf("cannot copy %s: %w", template, err)
		}
		if lib.Manifest.Library != template || len(lib.Assets) != 0 {
			return fmt.Errorf("expected a bundled source library at %s", template)
		}
		// Preserve the original license, credits and engine requirements.
		license, err := standardLibraries.ReadFile("std/LICENSE")
		if err != nil {
			return err
		}
		files = map[string]string{
			"cicada.mod": strings.Replace(string(lib.ManifestSource), "library "+template+"\n", "library "+name+"\n", 1),
			"LICENSE":    string(license),
		}
		for _, src := range lib.Manifest.SourcePaths() {
			files[src] = string(lib.content[src])
		}
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("library destination already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	target, err := filetarget.Create(dir)
	if err != nil {
		return err
	}
	dir = target.Physical
	parent = filepath.Dir(dir)
	stage, err := os.MkdirTemp(parent, ".cicada-new-library-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for file, data := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(stage, file)), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, file), []byte(data), 0644); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	created, err := readLibrary(name, "user", stage, root.FS(), nil)
	root.Close()
	if err != nil {
		return err
	}
	if created.Manifest.Library != name {
		return fmt.Errorf("library destination name does not match its manifest")
	}
	if err := os.Chmod(stage, 0755); err != nil {
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("library destination appeared during creation")
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(stage, dir)
}
