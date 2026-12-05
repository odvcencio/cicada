//go:build !tinygo && !js && !band

package limits

const (
	MaxTracks = NativeMaxTracks
	MaxVoices = NativeMaxVoices
)
