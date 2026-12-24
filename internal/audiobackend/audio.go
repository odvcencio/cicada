// Package audiobackend provides Cicada's native audio input and output backends.
package audiobackend

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"time"

	"m31labs.dev/cicada/host/capture"
)

type Name string

const (
	Tymbal Name = "tymbal"
	Oto    Name = "oto"
	Null   Name = "null"
)

var ErrUnsupported = errors.New("audio backend is unsupported on this platform")

var validNames = [...]Name{Tymbal, Oto, Null}

func ValidNames() []Name {
	return append([]Name(nil), validNames[:]...)
}

func validName(name string) bool {
	for _, valid := range validNames {
		if name == string(valid) {
			return true
		}
	}
	return false
}

// Select applies CLI, environment, and default precedence in that order.
func Select(flagValue string, flagSet bool, envValue string, fallback Name) (Name, error) {
	selected := string(fallback)
	if envValue != "" {
		selected = envValue
	}
	if flagSet {
		selected = flagValue
	}
	if !validName(selected) {
		return "", fmt.Errorf("unknown audio backend %q (valid: tymbal, oto, null)", selected)
	}
	return Name(selected), nil
}

func DefaultFor(command string) Name {
	return DefaultForOS(command, runtime.GOOS)
}

func DefaultForOS(command, goos string) Name {
	if (command == "play" || command == "studio") && (goos == "windows" || goos == "linux" || goos == "darwin") {
		return Tymbal
	}
	return Oto
}

// ParseFlag removes --audio and its value from a command's arguments. The
// last occurrence wins; argument validation and env precedence are handled by
// Select.
func ParseFlag(args []string) (rest []string, value string, set bool, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--audio" {
			if i+1 >= len(args) {
				return nil, "", false, fmt.Errorf("--audio needs a value (valid: tymbal, oto, null)")
			}
			i++
			value, set = args[i], true
			continue
		}
		if strings.HasPrefix(arg, "--audio=") {
			value, set = strings.TrimPrefix(arg, "--audio="), true
			continue
		}
		rest = append(rest, arg)
	}
	return rest, value, set, nil
}

type Device struct {
	ID, Name                         string
	Inputs, Outputs                  int
	SampleRates                      []int
	DefaultInput                     bool
	DefaultOutput                    bool
	MinPeriod, MaxPeriod             int
	DefaultPeriod, FundamentalPeriod int
}

type Config struct {
	SampleRate        int
	Channels          int
	FramesPerPeriod   int
	Device            string
	CaptureDevice     string
	CaptureChannels   int
	AllowMissingInput bool
	// Capture receives timing and raw input before rendering or monitoring.
	// It runs on the audio thread and must not allocate or block.
	Capture func(capture.Block, [][]float32)
}

type Format struct {
	DeviceID        string
	CaptureID       string
	Backend         Name
	Host            string
	Device          string
	CaptureDevice   string
	SampleRate      int
	Channels        int
	CaptureChannels int
	CaptureRate     int // native input rate before conversion, if known
	FramesPerPeriod int
	Latency         time.Duration
	CaptureLatency  time.Duration
	Periods         int
	Priority        string
	HasDeadline     bool
}

// TimingSummary summarizes a timing distribution in microseconds.
type TimingSummary struct {
	Samples uint64  `json:"samples"`
	P50US   float64 `json:"p50_us"`
	P95US   float64 `json:"p95_us"`
	P99US   float64 `json:"p99_us"`
	MaxUS   float64 `json:"max_us"`
}

func summarizeLog2Histogram(buckets [32]uint64, maxDur time.Duration) TimingSummary {
	var total uint64
	for _, n := range buckets {
		if math.MaxUint64-total < n {
			total = math.MaxUint64
		} else {
			total += n
		}
	}
	out := TimingSummary{
		Samples: total,
		MaxUS:   float64(maxDur) / float64(time.Microsecond),
	}
	if total == 0 {
		return out
	}
	pct := func(p float64) float64 {
		target := uint64(math.Ceil(float64(total) * p))
		if target == 0 {
			target = 1
		}
		var cumulative uint64
		for i, v := range buckets {
			if math.MaxUint64-cumulative < v {
				cumulative = math.MaxUint64
			} else {
				cumulative += v
			}
			if cumulative >= target {
				return float64(uint64(1) << i)
			}
		}
		return float64(uint64(1) << (len(buckets) - 1))
	}
	out.P50US = pct(0.50)
	out.P95US = pct(0.95)
	out.P99US = pct(0.99)
	if out.MaxUS < out.P99US && out.MaxUS == 0 {
		out.MaxUS = out.P99US
	}
	return out
}

type Stats struct {
	Callbacks          uint64
	Dropouts           uint64
	Late               uint64
	CallbackMax        time.Duration
	CallbackTime       TimingSummary
	WakeLate           TimingSummary
	WakeInterval       TimingSummary
	WakeLateMax        time.Duration
	WakeIntervalMax    time.Duration
	CallbackLoopAllocs uint64
}

type Callback func(input, output [][]float32) error

type Stream interface {
	Start() error
	Pause()
	StopClosesDevice() bool
	Err() error
	Close() error
	Format() Format
	Stats() Stats
}

type Backend interface {
	Name() Name
	CaptureSupported() bool
	Devices() ([]Device, bool, error)
	SampleRate(Config) (int, error)
	Open(Config, Callback) (Stream, error)
}

// InputAccess describes permission independently of discovery and playback.
type InputAccess string

const (
	InputAccessGranted     InputAccess = "granted"
	InputAccessPrompt      InputAccess = "prompt"
	InputAccessDenied      InputAccess = "denied"
	InputAccessRestricted  InputAccess = "restricted"
	InputAccessUnavailable InputAccess = "unavailable"
)

type inputAccessController interface {
	InputAccess() (InputAccess, error)
	RequestInputAccess(context.Context) error
}

// QueryInputAccess never opens an input or displays a system prompt.
func QueryInputAccess(backend Backend) (InputAccess, error) {
	if !backend.CaptureSupported() {
		return InputAccessUnavailable, nil
	}
	if controller, ok := backend.(inputAccessController); ok {
		return controller.InputAccess()
	}
	return InputAccessGranted, nil
}

// RequestInputAccess belongs to an explicit Enable input or Record action.
// Permission alone does not open, arm, or start a stream.
func RequestInputAccess(ctx context.Context, backend Backend) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !backend.CaptureSupported() {
		return fmt.Errorf("recording input is unavailable with this audio backend")
	}
	if controller, ok := backend.(inputAccessController); ok {
		return controller.RequestInputAccess(ctx)
	}
	return nil
}

func New(name Name) (Backend, error) {
	switch name {
	case Null:
		return nullBackend{}, nil
	case Oto:
		return otoBackend{}, nil
	case Tymbal:
		return newTymbalBackend()
	default:
		return nil, fmt.Errorf("unknown audio backend %q (valid: tymbal, oto, null)", name)
	}
}

func audioConfigError(config Config) error {
	if config.SampleRate <= 0 || config.Channels < 1 || config.Channels > 2 || config.FramesPerPeriod <= 0 {
		return fmt.Errorf("audio format must have a positive sample rate and period, with 1 or 2 output channels")
	}
	if config.CaptureChannels < 0 || config.CaptureChannels > capture.MaxInputChannels {
		return fmt.Errorf("audio capture must request 0 through %d channels", capture.MaxInputChannels)
	}
	return nil
}
