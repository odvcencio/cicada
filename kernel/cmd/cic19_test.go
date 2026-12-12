package cmd_test

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"testing"

	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
)

type cic19Fixture struct {
	Version      int         `json:"version"`
	Tracks       uint8       `json:"tracks"`
	Capabilities uint32      `json:"capabilities"`
	Cases        []cic19Case `json:"cases"`
}
type cic19Case struct {
	Name         string      `json:"name"`
	GoOnly       bool        `json:"goOnly"`
	Capabilities *uint32     `json:"capabilities"`
	Tick         *string     `json:"tick"`
	Command      cmd.Command `json:"command"`
	Accept       bool        `json:"accept"`
}

func cic19LoadFixture(t *testing.T) cic19Fixture {
	t.Helper()
	data, err := os.ReadFile("testdata/command-fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture cic19Fixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Version != 1 || fixture.Tracks < 1 {
		t.Fatalf("fixture header: %+v", fixture)
	}
	for i := range fixture.Cases {
		if fixture.Cases[i].Tick != nil {
			tick, err := strconv.ParseInt(*fixture.Cases[i].Tick, 10, 64)
			if err != nil {
				tick = -1 // out-of-int64 ticks stay negative so Validate rejects them
			}
			fixture.Cases[i].Command.Tick = tick
		}
	}
	return fixture
}

func cic19Wire(c cmd.Command) [cmd.CommandSize]byte {
	var data [cmd.CommandSize]byte
	data[0], data[1] = byte(c.Op), c.Track
	binary.LittleEndian.PutUint16(data[2:4], c.Index)
	binary.LittleEndian.PutUint32(data[4:8], c.Arg0)
	binary.LittleEndian.PutUint32(data[8:12], c.Arg1)
	binary.LittleEndian.PutUint32(data[12:16], c.Pad)
	binary.LittleEndian.PutUint64(data[16:24], uint64(c.Tick))
	return data
}

// The shared fixture is the JS/Go parity contract: overall acceptance is the
// structural Validate plus the negotiated capability gate.
func TestCIC19SharedCommandFixtures(t *testing.T) {
	fixture := cic19LoadFixture(t)
	for _, tc := range fixture.Cases {
		caps := fixture.Capabilities
		if tc.Capabilities != nil {
			caps = *tc.Capabilities
		}
		structural := tc.Command.Validate(fixture.Tracks) == nil
		capable := cmd.RequiredCapabilities(tc.Command)&^caps == 0
		if got := structural && capable; got != tc.Accept {
			t.Errorf("%s: structural=%v capable=%v, want accept=%v (command %+v)", tc.Name, structural, capable, tc.Accept, tc.Command)
		}
		if _, err := cmd.EncodeCommand(tc.Command, fixture.Tracks); (err == nil) != structural {
			t.Errorf("%s: EncodeCommand err=%v, structural=%v", tc.Name, err, structural)
		}
		wire := cic19Wire(tc.Command)
		if _, err := cmd.DecodeCommand(wire[:], fixture.Tracks); (err == nil) != structural {
			t.Errorf("%s: DecodeCommand err=%v, structural=%v", tc.Name, err, structural)
		}
	}
}

func drawbarCommand(value float32) cmd.Command {
	return cmd.Command{Op: cmd.OpSetParam, Track: 0, Index: uint16(kernel.ParamKeysOrganDrawbar1), Arg0: math.Float32bits(value)}
}

func TestCIC19FractionalDrawbarRejectedEverywhere(t *testing.T) {
	bad := drawbarCommand(3.5)
	if err := bad.Validate(1); err == nil {
		t.Fatal("fractional drawbar passed Validate")
	}
	if _, err := cmd.EncodeCommand(bad, 1); err == nil {
		t.Fatal("fractional drawbar passed EncodeCommand")
	}
	wire := cic19Wire(bad)
	if _, err := cmd.DecodeCommand(wire[:], 1); err == nil {
		t.Fatal("fractional drawbar passed DecodeCommand")
	}
	good := drawbarCommand(3)
	if err := good.Validate(1); err != nil {
		t.Fatalf("integral drawbar rejected: %v", err)
	}
	goodWire := cic19Wire(good)
	if _, err := cmd.DecodeCommand(goodWire[:], 1); err != nil {
		t.Fatalf("integral drawbar decode rejected: %v", err)
	}
	if code := kernel.ValidateParamValue(kernel.ParamKeysOrganDrawbar1, 3.5); code == kernel.ParamValid {
		t.Fatal("kernel validation accepted fractional drawbar")
	} else if code != kernel.ParamNotWhole {
		t.Fatalf("kernel validation code = %v, want whole-number rejection", code)
	}
	if code := kernel.ValidateParamValue(kernel.ParamKeysOrganDrawbar1, 3); code != kernel.ParamValid {
		t.Fatalf("kernel validation rejected integral drawbar: %v", code)
	}
	// Toggle and the explicit -infinity off sentinel share the same helper.
	if code := kernel.ValidateParamValue(kernel.ParamMixMute, 0.5); code != kernel.ParamNotToggle {
		t.Fatalf("toggle code = %v, want toggle rejection", code)
	}
	if code := kernel.ValidateParamValue(kernel.ParamMixGain, float32(math.Inf(-1))); code != kernel.ParamValid {
		t.Fatalf("switchable -infinity rejected: %v", code)
	}
	if code := kernel.ValidateParamValue(kernel.ParamMixPan, float32(math.Inf(-1))); code != kernel.ParamNotFinite {
		t.Fatalf("non-switchable -infinity code = %v, want finite rejection", code)
	}
	if allocations := testing.AllocsPerRun(1000, func() {
		_ = kernel.ValidateParamValue(kernel.ParamKeysOrganDrawbar1, 3)
		_ = good.Validate(1)
	}); allocations != 0 {
		t.Fatalf("valid parameter validation allocated %v times", allocations)
	}
}
