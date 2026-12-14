//go:build !tinygo || band

package drum

// samplerLanesEnabled keeps pack-backed kit lanes out of portable (TinyGo)
// kernels, whose images refuse them; native builds and the band kernel play them.
const samplerLanesEnabled = true

func samplerZoneMessage(lane Lane, bank *SamplerBank, note uint8) string {
	name := bank.SamplerName
	if name == "" {
		name = "unknown sampler"
	}
	manifest := bank.ManifestPath
	if manifest == "" {
		manifest = "unknown manifest"
	}
	laneName := "unknown lane"
	if lane < LaneCount {
		laneName = Names[lane]
	}
	return "sampler kit lane " + laneName + " note " + samplerDiagUint(uint64(note)) +
		" has no attack sample in sampler \"" + name + "\" (manifest \"" + manifest + "\")"
}

func samplerDiagUint(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	for i := len(buf); v > 0; {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
		if v == 0 {
			return string(buf[i:])
		}
	}
	return "0"
}
