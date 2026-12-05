// Package buildinfo names the running binary: its version, its source
// revision and its sound revision.
package buildinfo

import (
	"runtime"
	"runtime/debug"
)

// Version is set at link time for releases:
//
//	-X m31labs.dev/cicada/internal/buildinfo.Version=<tag>
//
// When it is empty, Current falls back to the module version in the build
// information, then to "dev".
var Version string

// SoundRevision is the sound revision of this source tree. It increases when
// a fix changes how existing songs sound. See docs/spec/sound-revisions.md.
const SoundRevision = 2

// Info is what a binary reports about itself.
type Info struct {
	Version       string
	Revision      string // vcs.revision, empty when the build had no VCS stamp
	Modified      bool   // vcs.modified
	Go            string
	SoundRevision int
}

// Current reports the running binary.
func Current() Info {
	return Resolve(Version, debug.ReadBuildInfo)
}

// Resolve builds Info from a linked version and a build-info reader. The
// version is the linked one if non-empty, else the module version (ignoring
// "(devel)"), else "dev".
func Resolve(linked string, read func() (*debug.BuildInfo, bool)) Info {
	info := Info{Version: linked, Go: runtime.Version(), SoundRevision: SoundRevision}
	if read != nil {
		if bi, ok := read(); ok && bi != nil {
			if info.Version == "" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
				info.Version = bi.Main.Version
			}
			for _, s := range bi.Settings {
				switch s.Key {
				case "vcs.revision":
					info.Revision = s.Value
				case "vcs.modified":
					info.Modified = s.Value == "true"
				}
			}
		}
	}
	if info.Version == "" {
		info.Version = "dev"
	}
	return info
}
