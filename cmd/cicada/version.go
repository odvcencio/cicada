package main

import (
	"encoding/json"
	"fmt"
	"io"

	"m31labs.dev/cicada/internal/buildinfo"
)

const versionSchema = "cicada.version.v1"

const versionUsage = "usage: cicada version [--json]"

type versionDocument struct {
	Schema        string `json:"schema"`
	Version       string `json:"version"`
	Revision      string `json:"revision"`
	Modified      bool   `json:"modified"`
	Go            string `json:"go"`
	SoundRevision int    `json:"sound_revision"`
}

// versionCommand prints the binary's version, source revision and sound
// revision.
func versionCommand(args []string, stdout, stderr io.Writer) int {
	return writeVersion(args, buildinfo.Current(), stdout, stderr)
}

func writeVersion(args []string, info buildinfo.Info, stdout, stderr io.Writer) int {
	asJSON := false
	for _, arg := range args {
		switch arg {
		case "--json", "--json=true":
			asJSON = true
		default:
			fmt.Fprintln(stderr, versionUsage)
			return 2
		}
	}
	if asJSON {
		documentWritten.Store(true)
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(versionDocument{versionSchema, info.Version, info.Revision, info.Modified, info.Go, info.SoundRevision}); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	revision := info.Revision
	if revision == "" {
		revision = "unknown"
	} else if len(revision) > 12 {
		revision = revision[:12]
	}
	if info.Modified {
		revision += "+modified"
	}
	fmt.Fprintf(stdout, "cicada %s (%s) sound revision %d\n", info.Version, revision, info.SoundRevision)
	return 0
}
