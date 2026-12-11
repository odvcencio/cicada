package runlog

import "strings"

// The catalog of stage names and glitch sources (design section 2.8, item
// 3). They are data that trends compare across binaries, so a rename is a
// breaking change: a test pins the list. A name with N stands for a number,
// as in render.pass.2.replay.
var StageNames = []string{
	"inspect",
	"inspect.read",
	"inspect.parse",
	"inspect.semantic",
	"inspect.compile",
	"theory.read",
	"analyze.compile",
	"analyze.stems",
	"analyze.measure",
	"analyze.pitch",
	"prove.judge",
	"audition.pictures",
	"render.synthesize",
	"render.measure",
	"render.normalize.preview",
	"render.normalize.final",
	"render.pass.N.synthesize",
	"render.pass.N.replay",
	"render.pass.N.measure",
	"render.copy_best",
	"render.stems",
	"describe",
	"deliver",
	"fidelity.hash",
	"apply.plan",
	"apply.write",
	"apply.render_check",
	"apply.log",
}

// GlitchSources are the sources of a glitch event (design section 2.4).
var GlitchSources = []string{
	"engine_overload",
	"late_command",
	"device_dropout",
	"device_late",
	"browser_underrun",
	"stream_missing",
	"engine_fault",
}

var (
	stageExact    = map[string]bool{}
	stageNumbered []numberedStage
)

// numberedStage is a name such as render.pass.N.replay, split around N.
type numberedStage struct{ prefix, suffix string }

func init() {
	for _, name := range StageNames {
		if before, after, ok := strings.Cut(name, ".N."); ok {
			stageNumbered = append(stageNumbered, numberedStage{before + ".", "." + after})
			continue
		}
		stageExact[name] = true
	}
}

// KnownStage reports whether name is in the catalog, with N read as a
// number. It does not allocate.
func KnownStage(name string) bool {
	if stageExact[name] {
		return true
	}
	for _, p := range stageNumbered {
		if !strings.HasPrefix(name, p.prefix) || !strings.HasSuffix(name, p.suffix) {
			continue
		}
		mid := name[len(p.prefix) : len(name)-len(p.suffix)]
		if mid == "" {
			continue
		}
		digits := true
		for i := 0; i < len(mid); i++ {
			if mid[i] < '0' || mid[i] > '9' {
				digits = false
				break
			}
		}
		if digits && len(p.prefix)+len(mid)+len(p.suffix) == len(name) {
			return true
		}
	}
	return false
}

// KnownGlitchSource reports whether source is in the catalog.
func KnownGlitchSource(source string) bool {
	for _, s := range GlitchSources {
		if s == source {
			return true
		}
	}
	return false
}
