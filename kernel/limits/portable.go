//go:build (tinygo || (js && !cicada_native_limits)) && !band

package limits

const (
	MaxTracks = PortableMaxTracks
	MaxVoices = PortableMaxVoices
)
