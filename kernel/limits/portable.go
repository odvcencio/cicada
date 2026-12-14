//go:build (tinygo || js) && !band

package limits

const (
	MaxTracks = PortableMaxTracks
	MaxVoices = PortableMaxVoices
)
