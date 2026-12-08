package paramdefs

import "slices"

// StaticEffectSettings lists the settings of effect kinds that have settings
// but no live control and no registry row: they are fixed when the score is
// built. A macro, a lane or a scene setting that names one is refused with
// InsertKindRefusal (the effect has no live controls yet) instead of "unknown
// setting". A test in internal/controls compares the clipper's list with the
// controls the catalog prints.
var StaticEffectSettings = map[string][]string{
	"clipper": {"ceiling", "shape", "knee", "oversample", "mix"},
}

// IsStaticEffectSetting reports whether setting is a setting of kind that is
// fixed when the score is built.
func IsStaticEffectSetting(kind, setting string) bool {
	return slices.Contains(StaticEffectSettings[kind], setting)
}
