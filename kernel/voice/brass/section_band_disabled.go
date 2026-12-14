//go:build tinygo && !band

package brass

// The tiny core kernel keeps this stub inert so the band Section adds zero
// bytes to cicada-kernel.wasm. Every method is a no-op in the tiny core
// build; the band build (tag "band") and all native builds use the real
// implementation in section_band_enabled.go.

// MaxSectionDesks matches the enabled build.
const MaxSectionDesks = 8

// SectionConfig matches the enabled build.
type SectionConfig struct {
	Desks          int
	Spread         float32
	CorrelationRho float32
}

func normalizeSectionConfigStub(cfg SectionConfig) SectionConfig {
	if cfg.Desks <= 0 {
		cfg.Desks = 4
	}
	if cfg.Desks > MaxSectionDesks {
		cfg.Desks = MaxSectionDesks
	}
	if cfg.Spread == 0 || cfg.Spread != cfg.Spread {
		cfg.Spread = 0.7
	}
	if cfg.Spread < 0 {
		cfg.Spread = 0
	}
	if cfg.Spread > 1 {
		cfg.Spread = 1
	}
	if cfg.CorrelationRho == 0 || cfg.CorrelationRho != cfg.CorrelationRho {
		cfg.CorrelationRho = 0.35
	}
	if cfg.CorrelationRho < 0 {
		cfg.CorrelationRho = 0
	}
	if cfg.CorrelationRho > 1 {
		cfg.CorrelationRho = 1
	}
	return cfg
}

type sectionArgError string

func (e sectionArgError) Error() string { return string(e) }

var errInvalidSectionArgs = sectionArgError("brass: invalid section arguments")

// Section is the inert tiny-core stand-in for the band brass section.
type Section struct {
	cfg        SectionConfig
	sampleRate int
	profile    Profile
}

// NewSection returns an inert section in the tiny core build, validating
// arguments as the enabled build does.
func NewSection(sampleRate int, profile Profile, cfg SectionConfig, seed uint64) (*Section, error) {
	if sampleRate <= 0 || profile >= ProfileCount {
		return nil, errInvalidSectionArgs
	}
	return &Section{cfg: normalizeSectionConfigStub(cfg), sampleRate: sampleRate, profile: profile}, nil
}

// Reset is a no-op in the tiny core build.
func (s *Section) Reset() {}

// BeginPhrase is a no-op in the tiny core build.
func (s *Section) BeginPhrase(midiNote int, vel float32) {}

// BeginChord is a no-op in the tiny core build.
func (s *Section) BeginChord(notes []int, vel float32) {}

// JoinChord is a no-op in the tiny core build.
func (s *Section) JoinChord(notes []int) {}

// Retongue is a no-op in the tiny core build.
func (s *Section) Retongue(vel float32) {}

// Release is a no-op in the tiny core build.
func (s *Section) Release(cutoff bool) {}

// SetExpression is a no-op in the tiny core build.
func (s *Section) SetExpression(dynamic DynamicLevel, pressure, edge, pitchBendCents float32) {}

// ProcessStereo is a no-op in the tiny core build (mixing silence).
func (s *Section) ProcessStereo(left, right []float32) {}

// ActiveDesks always reports zero in the tiny core build.
func (s *Section) ActiveDesks() int { return 0 }

// DeskPitchResiduals always reports zero in the tiny core build.
func (s *Section) DeskPitchResiduals(out []float32) int { return 0 }
