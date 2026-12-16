package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"m31labs.dev/cicada/edition"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

const libUsage = "usage: cicada lib list | show PATH | new PATH [--dir DIR] [--from std/NAME] | update [PATH] | vendor"

func libCommand(args []string, output io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", libUsage)
	}
	if (args[0] == "list" || args[0] == "show") && hasJSONFlag(args) {
		var rest []string
		for _, arg := range args[1:] {
			if arg != "--json" && arg != "--json=true" {
				rest = append(rest, arg)
			}
		}
		path := ""
		if args[0] == "show" && len(rest) == 1 {
			path = rest[0]
		} else if len(rest) != 0 || args[0] == "show" {
			writeAgentJSON(output, libraryDocument{Schema: librarySchema, Error: &jsonError{Code: "usage", Message: libUsage}})
			return fmt.Errorf("%s", libUsage)
		}
		document, code, err := libraryJSON(path)
		if err != nil {
			document.Error = &jsonError{Code: code, Message: err.Error()}
		}
		if writeErr := writeAgentJSON(output, document); writeErr != nil {
			return writeErr
		}
		return err
	}
	if args[0] == "new" {
		return libNewCommand(args[1:], output)
	}
	if len(args) == 2 && args[0] == "show" {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		lib, err := project.InspectLibrary(root, args[1])
		if err != nil {
			return err
		}
		fmt.Fprintf(output, "%s\nresolved: %s (%s)\nhash: sha256:%s\n\nManifest:\n%s", lib.Path, lib.Kind, lib.Root, lib.SHA256, lib.ManifestSource)
		if len(lib.ManifestSource) > 0 && lib.ManifestSource[len(lib.ManifestSource)-1] != '\n' {
			fmt.Fprintln(output)
		}
		fmt.Fprintln(output, "\nDeclarations:")
		for _, name := range libraryDeclarations(lib) {
			fmt.Fprintln(output, "  "+name)
		}
		fmt.Fprintln(output, "\nAssets:")
		for _, name := range lib.Assets {
			fmt.Fprintln(output, "  "+name)
		}
		return nil
	}
	if len(args) == 1 && args[0] == "list" {
		root, err := projectRoot()
		if err != nil {
			return err
		}
		libraries, err := project.ListLibraries(root)
		if err != nil {
			return err
		}
		for _, library := range libraries {
			fmt.Fprintf(output, "%s\t%s\n", library.Kind, library.Path)
		}
		return nil
	}
	if (args[0] != "update" || len(args) > 2) && (args[0] != "vendor" || len(args) != 1) {
		return fmt.Errorf("%s", libUsage)
	}
	root, err := projectRoot()
	if err != nil {
		return err
	}
	paths, err := projectScorePaths(root)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("project has no scores")
	}
	if args[0] == "update" {
		_, manifest, err := edition.ScoreEdition(paths[0])
		if err != nil {
			return err
		}
		pinRoot := filepath.Dir(paths[0])
		if manifest != "" {
			pinRoot = filepath.Dir(manifest)
		}
		unlock, err := project.LockLibraryPins(pinRoot)
		if err != nil {
			return err
		}
		defer unlock()
	}
	var sources *project.Sources
	// Legacy manifests load independent scores. Their imports share one sum.
	for _, path := range paths {
		current, err := project.ReadSources(path, nil)
		if err != nil {
			return err
		}
		if sources == nil {
			sources = current
		} else {
			if filepath.Clean(current.Root) != filepath.Clean(sources.Root) {
				return fmt.Errorf("CICADA-LIB-ROOT: scores in %q and %q use separate library pins; run cicada lib update from each score directory or add a shared cicada.mod", sources.Root, current.Root)
			}
			sources.Imports = append(sources.Imports, current.Imports...)
			for name, lib := range current.Libraries {
				if sources.Libraries[name] == nil {
					sources.Libraries[name] = lib
					sources.LibraryOrder = append(sources.LibraryOrder, name)
				}
			}
		}
	}
	if args[0] == "vendor" {
		changes, err := sources.VendorLibraries(sources.Root)
		if err != nil {
			return err
		}
		for _, change := range changes {
			fmt.Fprintln(output, change)
		}
		if len(changes) == 0 {
			fmt.Fprintln(output, "libraries are already vendored")
		}
		return nil
	}
	name := ""
	if len(args) == 2 {
		name = args[1]
		if !edition.ValidLibraryPath(name) {
			return fmt.Errorf("CICADA-LIB-PATH: invalid library path")
		}
	}
	data, changes, err := sources.UpdateLibraries(name)
	if err != nil {
		return err
	}
	if len(changes) != 0 {
		if err := writeNewAtomic(filepath.Join(sources.Root, "cicada.sum"), data); err != nil {
			return err
		}
		for _, change := range changes {
			fmt.Fprintln(output, change)
		}
	} else if _, err := os.Stat(filepath.Join(sources.Root, "cicada.sum")); os.IsNotExist(err) {
		if err := writeNewAtomic(filepath.Join(sources.Root, "cicada.sum"), data); err != nil {
			return err
		}
	}
	if len(changes) == 0 {
		fmt.Fprintln(output, "library pins are unchanged")
	}
	return nil
}

func libNewCommand(args []string, output io.Writer) error {
	if len(args) == 0 || len(args)%2 == 0 {
		return fmt.Errorf("%s", libUsage)
	}
	name := args[0]
	var dir, template string
	for i := 1; i < len(args); i += 2 {
		value := args[i+1]
		switch {
		case value == "" || strings.HasPrefix(value, "--"):
			return fmt.Errorf("%s", libUsage)
		case args[i] == "--dir" && dir == "":
			dir = value
		case args[i] == "--from" && template == "":
			template = value
		default:
			return fmt.Errorf("%s", libUsage)
		}
	}
	if dir == "" {
		if filepath.IsAbs(name) || filepath.VolumeName(name) != "" || strings.HasPrefix(name, ".") || strings.ContainsRune(name, '\\') {
			dir = name
			name = filepath.Base(filepath.Clean(dir))
		} else {
			if !edition.ValidLibraryPath(name) {
				return fmt.Errorf("CICADA-LIB-PATH: invalid library path")
			}
			base, err := project.UserLibraryDir()
			if err != nil {
				return err
			}
			dir = filepath.Join(base, filepath.FromSlash(name))
		}
	}
	if err := project.NewLibraryFrom(name, dir, template); err != nil {
		return err
	}
	fmt.Fprintf(output, "created library %s in %s\n", name, dir)
	return nil
}

// libraryDeclarations are the names a library declares, sorted.
func libraryDeclarations(lib *project.Library) []string {
	names := []string{}
	for name := range notation.DeclarationNames(lib.Files) {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
