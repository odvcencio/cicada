//go:build tinygo && !band

package seq

// Marching-band strokes are excluded from the tinygo core kernel
// (cicada-kernel.wasm stays 0 bytes larger): every symbol the enabled
// build provides exists here as a zero-cost stub, so callers compile
// unchanged and simply schedule no flam grace, no alternation state
// beyond the left hand, and no buzz envelope.

type Hand int

const (
	HandLeft Hand = iota
	HandRight
)

func (h Hand) String() string {
	if h == HandRight {
		return "right"
	}
	return "left"
}

func (h Hand) Opposite() Hand {
	if h == HandRight {
		return HandLeft
	}
	return HandRight
}

type StickZone int

const (
	ZoneCenter StickZone = iota
	ZoneEdge
	ZoneRim
	ZoneStick
)

func (z StickZone) String() string {
	switch z {
	case ZoneEdge:
		return "edge"
	case ZoneRim:
		return "rim"
	case ZoneStick:
		return "stick"
	default:
		return "center"
	}
}

type StrokeKind int

const (
	StrokeTap StrokeKind = iota
	StrokeAccent
	StrokeFlam
	StrokeDouble
	StrokeBuzz
)

func (k StrokeKind) String() string {
	switch k {
	case StrokeAccent:
		return "accent"
	case StrokeFlam:
		return "flam"
	case StrokeDouble:
		return "double"
	case StrokeBuzz:
		return "buzz"
	default:
		return "tap"
	}
}

const (
	MinFlamMS      = 18.0
	MaxFlamMS      = 35.0
	DefaultFlamMS  = 26.0
	GhostVelocity  = 48
	TapVelocity    = 92
	AccentVelocity = 118
)

func ClampFlamMS(spacingMS float64) float64 { return DefaultFlamMS }

func FlamOffsetSamples(sampleRate int, spacingMS float64) int { return 0 }

func FlamDelaySamples(bpmMilli int64, sampleRate int, spacingMS float64) int { return 0 }

func FlamSpacingMS(sampleRate, offsetSamples int) float64 { return 0 }

func BuzzRollEnvelope(sampleRate int, durationFrames int, pressDensity float32) []float32 {
	return []float32{}
}

func VelocityForStroke(kind StrokeKind, ghost, accent bool) uint8 { return TapVelocity }

func GraceVelocity() uint8        { return GhostVelocity }
func SecondStrokeVelocity() uint8 { return TapVelocity }

func ZoneForStroke(kind StrokeKind) StickZone { return ZoneCenter }

type HandAlternator struct{}

func NewHandAlternator(start Hand, takesPerHand int) *HandAlternator { return &HandAlternator{} }
func (a *HandAlternator) Reset()                                     {}
func (a *HandAlternator) ResetTo(hand Hand)                          {}
func (a *HandAlternator) Peek() Hand                                 { return HandLeft }
func (a *HandAlternator) Next(kind StrokeKind) Hand                  { return HandLeft }
func (a *HandAlternator) Take(hand Hand) int                         { return 0 }
func (a *HandAlternator) NextTake(hand Hand) int                     { return 0 }
func (a *HandAlternator) TakesPerHand() int                          { return 2 }
func (a *HandAlternator) Zone(kind StrokeKind) StickZone             { return ZoneCenter }
func (a *HandAlternator) Velocity(kind StrokeKind, ghost bool) uint8 { return TapVelocity }

type PlannedStroke struct {
	Kind               StrokeKind
	Hand               Hand
	Take               int
	Zone               StickZone
	Velocity           uint8
	OffsetSamples      int
	GraceOffsetSamples int
	GraceVelocity      uint8
}

func (a *HandAlternator) Plan(kind StrokeKind, bpmMilli int64, sampleRate int, spacingMS float64) PlannedStroke {
	return PlannedStroke{Kind: kind, Hand: HandLeft, Velocity: TapVelocity}
}

func (a *HandAlternator) PlanStroke(kind StrokeKind, bpmMilli int64, sampleRate int, spacingMS float64) PlannedStroke {
	return a.Plan(kind, bpmMilli, sampleRate, spacingMS)
}

// StrokeZone is the contact-planner spelling of StickZone.
type StrokeZone = StickZone

// PlannedContact exists here so callers compile unchanged; the tinygo core
// schedules no contacts.
type PlannedContact struct {
	Frame        int64
	Lane         uint8
	StrokeID     uint64
	Hand         Hand
	Zone         StrokeZone
	Take         uint8
	Force        float32
	Pressure     float32
	ParentRollID uint64
}

const (
	ContactQueueCapacity  = 64
	ContactsPerBlockLimit = 16
	ContactBlockFrames    = 128
)

type ContactError string

func (e ContactError) Error() string { return string(e) }

const (
	ErrContactQueueFull  ContactError = "contact queue is full"
	ErrContactBlockLimit ContactError = "contact block limit exceeded"
	ErrNilContactQueue   ContactError = "contact queue is nil"
)

// ContactQueue is an empty stub in the tinygo core build.
type ContactQueue struct{}

func (q *ContactQueue) Len() int { return 0 }
func (q *ContactQueue) Reset()   {}
func (q *ContactQueue) Push(PlannedContact) error {
	return ErrContactQueueFull
}
func (q *ContactQueue) Pop() (PlannedContact, bool)   { return PlannedContact{}, false }
func (q *ContactQueue) Peek() (PlannedContact, bool)  { return PlannedContact{}, false }
func (q *ContactQueue) At(int) (PlannedContact, bool) { return PlannedContact{}, false }

func PlanStrokeInto(alt *HandAlternator, seed uint64, frame int64, lane uint8, strokeID uint64, kind StrokeKind, velocity uint8, pressure float32, tempoBPM float64, sampleRate int, dst *ContactQueue) (int, error) {
	return 0, nil
}

func CompileRollContacts(alt *HandAlternator, seed uint64, startFrame int64, durationFrames int64, lane uint8, rollID uint64, intervalMS float64, sampleRate int, pressure float32, velocity uint8, dst *ContactQueue) (int, error) {
	return 0, nil
}

// BuzzRollState is the scalar envelope stub: no roll is ever sounded here.
type BuzzRollState struct{}

func (s *BuzzRollState) Start(sampleRate int, durationFrames int, pressDensity float32) {}
func (s *BuzzRollState) Trigger()                                                       {}
func (s *BuzzRollState) Reset()                                                         {}
func (s *BuzzRollState) Next() float32                                                  { return 0 }
