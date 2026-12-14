//go:build !tinygo || band

package engine

// sampleChordsEnabled lets sampler and pack tracks start every note of a chord
// step. Portable images refuse sampler chords, so TinyGo builds keep the
// single-note path.
const sampleChordsEnabled = true

// MissingZoneDiagnostic reports the last attack-zone miss on this voice in
// sampler, manifest, note and velocity terms. It allocates and must only be
// called off the audio thread (cold preparation, fault reporting, tests);
// the render path keeps the static errPackZoneMissing instead.
func (v *packVoice) MissingZoneDiagnostic() string {
	name := v.samplerName
	if name == "" {
		name = "unknown sampler"
	}
	manifest := v.manifestPath
	if manifest == "" {
		manifest = "unknown manifest"
	}
	return "sample pack \"" + name + "\" (manifest \"" + manifest + "\") note " + diagUint(uint64(v.missingNote)) +
		" velocity " + diagUint(uint64(v.missingVelocity)) + " has no attack zone"
}
