//go:build tinygo && !band

package drum

const samplerLanesEnabled = false

func samplerZoneMessage(Lane, *SamplerBank, uint8) string {
	return "sampler kit lane note has no attack sample in its pack"
}
