//go:build tinygo && !band

package spatial

type sectionStubError string

func (e sectionStubError) Error() string { return string(e) }

var errInvalidSectionStub = sectionStubError("invalid section stage arguments")

// FieldView selects the listener position model for a FieldBus.
type FieldView int

const (
	// FieldViewNearStand is a listener close to a stand.
	FieldViewNearStand FieldView = iota
	// FieldViewField is a listener out in the field.
	FieldViewField
	// FieldViewConcertHall is a listener in a symphonic concert hall.
	FieldViewConcertHall
)

// FieldConfig mirrors the enabled build; the tiny core build keeps the API
// (so callers compile unchanged) but renders the dry pair directly.
type FieldConfig struct {
	View            FieldView
	DistanceMeters  float64
	StandReturnGain float64
	LateDecaySec    float64
	LateDampHz      float64
	Width           float64
}

// FieldEarlyTapCount is the number of discrete stand-return taps per channel.
const FieldEarlyTapCount = 6

// FieldEarlyTapMsL/R are the fixed stand-return tap delays in milliseconds.
var (
	FieldEarlyTapMsL = [FieldEarlyTapCount]float64{35, 48, 63, 79, 94, 110}
	FieldEarlyTapMsR = [FieldEarlyTapCount]float64{39, 44, 59, 72, 88, 103}
)

// DefaultFieldConfig returns the usable default configuration for a view.
func DefaultFieldConfig(view FieldView) FieldConfig {
	if view == FieldViewConcertHall {
		return DefaultConcertHallConfig()
	}
	if view == FieldViewField {
		return FieldConfig{View: FieldViewField, DistanceMeters: 30, StandReturnGain: 0.40,
			LateDecaySec: 1.35, LateDampHz: 3600, Width: 1}
	}
	return FieldConfig{View: FieldViewNearStand, DistanceMeters: 3, StandReturnGain: 0.55,
		LateDecaySec: 0.9, LateDampHz: 6500, Width: 1}
}

// DefaultConcertHallConfig mirrors the enabled build; the tiny core build
// records the configuration without rendering it.
func DefaultConcertHallConfig() FieldConfig {
	return FieldConfig{View: FieldViewConcertHall, DistanceMeters: 2.4, StandReturnGain: 1.25,
		LateDecaySec: 2.35, LateDampHz: 4600, Width: 1.42}
}

// DefaultBandFieldConfig mirrors the enabled build; the tiny core build
// records the configuration without rendering it.
func DefaultBandFieldConfig() FieldConfig {
	return FieldConfig{View: FieldViewField, DistanceMeters: 14.0, StandReturnGain: 0.94, LateDecaySec: 1.58, LateDampHz: 2350, Width: 1.46}
}

// DefaultBandSeats mirrors the enabled build (marching-band placement);
// the tiny core build only records the seats.
func DefaultBandSeats() [RankGroupCount]SeatConfig {
	return [RankGroupCount]SeatConfig{
		{Group: RankLead, DistanceMeters: 3.2, Pan: -0.58, BellAngleDeg: 6, HighShelfDB: 1.0, EarlyGain: 0.95},
		{Group: RankInner, DistanceMeters: 4.8, Pan: 0.56, BellAngleDeg: 22, HighShelfDB: -0.5, EarlyGain: 1.05},
		{Group: RankLow, DistanceMeters: 6.4, Pan: -0.34, BellAngleDeg: 28, HighShelfDB: -1.5, EarlyGain: 1.10},
		{Group: RankBattery, DistanceMeters: 8.5, Pan: 0.44, BellAngleDeg: 14, HighShelfDB: 0.2, EarlyGain: 1.20},
	}
}

// DefaultOrchestraSeats mirrors the enabled build (canonical symphonic
// seating); the tiny core build only records the seats.
func DefaultOrchestraSeats() [RankGroupCount]SeatConfig {
	return [RankGroupCount]SeatConfig{
		{Group: RankLead, DistanceMeters: 2.5, Pan: -0.52, BellAngleDeg: 8, HighShelfDB: 0.0, EarlyGain: 1.0},
		{Group: RankInner, DistanceMeters: 3.5, Pan: 0.44, BellAngleDeg: 18, HighShelfDB: 0.0, EarlyGain: 1.0},
		{Group: RankLow, DistanceMeters: 5.5, Pan: 0.22, BellAngleDeg: 20, HighShelfDB: -0.8, EarlyGain: 0.95},
		{Group: RankBattery, DistanceMeters: 7.0, Pan: -0.28, BellAngleDeg: 14, HighShelfDB: 0.5, EarlyGain: 1.05},
	}
}

// FieldBus is the tinygo stub: it stores the configuration and passes the
// dry pair through bit-exactly, adding no size to the core kernel.
type FieldBus struct {
	sampleRate int
	cfg        FieldConfig
}

// NewFieldBus returns a stub bus for sampleRate.
func NewFieldBus(sampleRate int, cfg FieldConfig) *FieldBus {
	b := &FieldBus{sampleRate: sampleRate}
	b.SetConfig(cfg)
	return b
}

// Config returns the last configuration supplied.
func (b *FieldBus) Config() FieldConfig { return b.cfg }

// SampleRate returns the sample rate the bus was built for.
func (b *FieldBus) SampleRate() int {
	if b.sampleRate == 0 {
		return 48000
	}
	return b.sampleRate
}

// SetConfig records cfg; rendering stays a dry passthrough.
func (b *FieldBus) SetConfig(cfg FieldConfig) { b.cfg = cfg }

// Reset is a no-op: the stub holds no audio state.
func (b *FieldBus) Reset() {}

// ProcessSample returns the dry pair unchanged on the tinygo core build.
func (b *FieldBus) ProcessSample(dryL, dryR float32) (float32, float32) {
	return dryL, dryR
}

// RankGroup identifies a placement rank (section row) on the stage.
type RankGroup int

const (
	RankLead RankGroup = iota
	RankInner
	RankLow
	RankBattery
	RankGroupCount = 4
)

// SeatConfig mirrors the enabled build; the tiny core build only records it.
type SeatConfig struct {
	Group          RankGroup
	DistanceMeters float64
	Pan            float64
	BellAngleDeg   float64
	ExplicitMute   bool
	EarlyGain      float64
	HighShelfDB    float64
}

// SectionStage is the tinygo stub: summing the unmuted rank pairs with no
// delay lines, taps or shared field, adding no size to the core kernel.
type SectionStage struct {
	sampleRate   int
	driveLatency int
	busCfg       FieldConfig
	seats        [RankGroupCount]SeatConfig
}

// NewSectionStage returns a stub stage, validating arguments as the
// enabled build does.
func NewSectionStage(sampleRate int, seats [RankGroupCount]SeatConfig, busCfg FieldConfig, driveLatencyFrames int) (*SectionStage, error) {
	if sampleRate < 8000 || sampleRate > 192000 {
		return nil, errInvalidSectionStub
	}
	if driveLatencyFrames < 0 || driveLatencyFrames > 4*sampleRate {
		return nil, errInvalidSectionStub
	}
	for _, seat := range seats {
		if seat.Group < RankLead || seat.Group >= RankGroupCount {
			return nil, errInvalidSectionStub
		}
	}
	return &SectionStage{sampleRate: sampleRate, driveLatency: driveLatencyFrames, busCfg: busCfg, seats: seats}, nil
}

// SampleRate returns the sample rate the stage was built for.
func (s *SectionStage) SampleRate() int {
	if s == nil || s.sampleRate == 0 {
		return 48000
	}
	return s.sampleRate
}

// DelayFrames returns the drive latency; the stub adds no relative delay.
func (s *SectionStage) DelayFrames(group RankGroup) int {
	if s == nil || group < RankLead || group >= RankGroupCount {
		return 0
	}
	return s.driveLatency
}

// SetSeat records cfg for group.
func (s *SectionStage) SetSeat(group RankGroup, cfg SeatConfig) {
	if s == nil || group < RankLead || group >= RankGroupCount {
		return
	}
	s.seats[group] = cfg
}

// SetFieldConfig records cfg; rendering stays a dry sum.
func (s *SectionStage) SetFieldConfig(cfg FieldConfig) {
	if s != nil {
		s.busCfg = cfg
	}
}

// Reset is a no-op: the stub holds no audio state.
func (s *SectionStage) Reset() {}

// ProcessRanks sums the unmuted rank pairs unchanged.
func (s *SectionStage) ProcessRanks(in [RankGroupCount][2]float32) (float32, float32) {
	var l, r float32
	for g := range in {
		if s != nil && s.seats[g].ExplicitMute {
			continue
		}
		l += in[g][0]
		r += in[g][1]
	}
	return l, r
}

// ProcessRanksBlock renders the block frame by frame (see ProcessRanks).
func (s *SectionStage) ProcessRanksBlock(in [RankGroupCount][2][]float32, outL, outR []float32) {
	n := len(outL)
	if len(outR) < n {
		n = len(outR)
	}
	for i := 0; i < n; i++ {
		var frame [RankGroupCount][2]float32
		for g := 0; g < RankGroupCount; g++ {
			if i < len(in[g][0]) {
				frame[g][0] = in[g][0][i]
			}
			if i < len(in[g][1]) {
				frame[g][1] = in[g][1][i]
			}
		}
		outL[i], outR[i] = s.ProcessRanks(frame)
	}
	for i := n; i < len(outL); i++ {
		outL[i] = 0
	}
	for i := n; i < len(outR); i++ {
		outR[i] = 0
	}
}
