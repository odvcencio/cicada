package notation

// scaleNames is the list of scale names a `key` line accepts. Every other
// site that names scales (validators, generators, editors, the language
// server, schemas) is tested against ScaleNames.
var scaleNames = []string{
	"blues", "dorian", "harmonic", "locrian", "lydian", "major",
	"majpent", "melodic", "minor", "mixo", "pent", "phrygian",
}

// ScaleNames returns the twelve scale names a `key` line accepts, sorted.
// The caller may change the returned slice.
func ScaleNames() []string {
	return append([]string(nil), scaleNames...)
}

func scaleSet() map[string]bool {
	set := make(map[string]bool, len(scaleNames))
	for _, name := range scaleNames {
		set[name] = true
	}
	return set
}
