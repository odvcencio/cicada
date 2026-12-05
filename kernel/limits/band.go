//go:build band

package limits

// The band kernel is the portable kernel built with -tags band. It holds
// the voices of a marching band: sampler packs reserve a voice per note that
// can sound, and a tutti of thirteen instruments reserves more than 32.
const (
	MaxTracks = PortableMaxTracks
	MaxVoices = BandMaxVoices
)
