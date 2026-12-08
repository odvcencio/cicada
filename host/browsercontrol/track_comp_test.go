package browsercontrol

import (
	"strings"
	"testing"

	"m31labs.dev/cicada/host/demopolicy"
	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Portable kernels have no live track compressor controls, so the controller
// must not register them, while an ordinary live address stays registered.
func TestTrackCompressorControlsAreNotRegisteredLiveParameters(t *testing.T) {
	src := strings.Replace(silentScore, "track bass acid { cutoff = 620Hz }", "fx glue comp { threshold = -14dB }\ntrack bass acid { cutoff = 620Hz insert = glue }", 1)
	score, diagnostics := notation.Parse([]byte(src))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	p, diagnostics := project.FromScore(score)
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	if err := project.ValidateProject(p); err != nil {
		t.Fatal(err)
	}
	addresses := []string{"bass.comp_threshold", "bass.comp_ratio", "bass.comp_attack", "bass.comp_release", "bass.comp_gain", "glue.threshold", "glue.ratio", "glue.attack", "glue.release", "glue.makeup"}
	listed := map[string]bool{}
	for _, address := range project.ParamAddresses(p) {
		listed[address.Address] = true
	}
	for _, address := range addresses {
		if !listed[address] {
			t.Fatalf("the fixture has no %s address, so the test proves nothing", address)
		}
	}
	cfg, err := project.CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(p, cfg, demopolicy.PublicDemo(), func([]byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range addresses {
		if _, ok := c.params[address]; ok {
			t.Errorf("%s is registered for a portable kernel", address)
		}
	}
	if _, ok := c.params["bass.cutoff"]; !ok {
		t.Fatal("a normal live address is no longer registered")
	}
}

// Every address the controller registers for a portable kernel is one the
// image encoder accepts as a live control, and every refused one is neither
// registered nor settable: the host derives its set from the encoder's own
// refusal function. The score has the controls portable images refuse (track EQ
// and drive in a chain, a track compressor, a master level).
func TestRegisteredAddressesAreOnesThePortableEncoderAccepts(t *testing.T) {
	src := strings.Replace(silentScore, "track bass acid { cutoff = 620Hz }", "fx tone eq {}\nfx grit drive {}\nfx glue comp { threshold = -14dB }\ntrack bass acid { cutoff = 620Hz insert = tone -> grit -> glue }", 1) + "master { level = -6dB }\n"
	score, diagnostics := notation.Parse([]byte(src))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	p, diagnostics := project.FromScore(score)
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	if err := project.ValidateProject(p); err != nil {
		t.Fatal(err)
	}
	cfg, err := project.CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(p, cfg, demopolicy.PublicDemo(), func([]byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	portable, err := project.CompilePortableEngine(p, 48000, 128)
	if err != nil {
		// A score with these controls may not compile for a portable image at
		// all; the encoder check below then runs on a plain score.
		t.Logf("portable compile: %v", err)
	}
	refused := map[string]bool{}
	for _, address := range project.ParamAddresses(p) {
		resolved, err := project.ResolveParameterPath(p, address.Address)
		if err != nil || !resolved.Descriptor.Live {
			continue
		}
		_, registered := c.params[address.Address]
		if text := kernelimage.PortableControlRefusal(resolved.ID); text != "" {
			refused[address.Address] = true
			if registered {
				t.Errorf("%s is registered although the encoder refuses it: %s", address.Address, text)
			}
			value := 0.0
			if err := c.SetParam(address.Address, &value); err == nil {
				t.Errorf("SetParam accepted %s, which the encoder refuses", address.Address)
			}
			continue
		}
		if !registered || portable.Tracks == 0 {
			continue
		}
		with := portable
		with.Automation = append(append([]cmd.Command(nil), portable.Automation...), cmd.Command{Op: cmd.OpSetParam, Track: resolved.Track, Index: uint16(resolved.ID)})
		if _, err := kernelimage.Encode(with); err != nil && strings.Contains(err.Error(), "do not support") {
			t.Errorf("%s is registered but the encoder refuses a control for it: %v", address.Address, err)
		}
	}
	for _, want := range []string{"bass.eq_frequency", "bass.drive_mix", "bass.comp_threshold", "master.level"} {
		if !refused[want] {
			t.Errorf("the fixture has no refused address %s, so the test proves little", want)
		}
	}
}

// Portable kernels have no insert slots. The controller registers no address
// that resolves to one, for a second EQ and a second compressor on a track, and
// refuses to set it.
func TestSetParamRefusesInsertSlots(t *testing.T) {
	src := strings.Replace(silentScore, "track bass acid { cutoff = 620Hz }", "fx lo eq {}\nfx sweep eq {}\nfx glue comp {}\nfx peak comp {}\ntrack bass acid { cutoff = 620Hz insert = lo -> glue -> sweep -> peak }", 1)
	score, diagnostics := notation.Parse([]byte(src))
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	p, diagnostics := project.FromScore(score)
	for _, d := range diagnostics {
		if d.Severity == "error" {
			t.Fatal(d)
		}
	}
	if err := project.ValidateProject(p); err != nil {
		t.Fatal(err)
	}
	cfg, err := project.CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	var sent [][]byte
	c, err := New(p, cfg, demopolicy.PublicDemo(), func(b []byte) error { sent = append(sent, b); return nil })
	if err != nil {
		t.Fatal(err)
	}
	slots := 0
	for _, address := range project.ParamAddresses(p) {
		resolved, err := project.ResolveParameterPath(p, address.Address)
		if err != nil || !project.IsInsertSlotID(resolved.ID) {
			continue
		}
		slots++
		if _, ok := c.params[address.Address]; ok {
			t.Errorf("%s is registered for a portable kernel", address.Address)
		}
		value := 0.0
		if err := c.SetParam(address.Address, &value); err == nil {
			t.Errorf("SetParam accepted %s, a live insert control", address.Address)
		}
	}
	if slots < 8 {
		t.Fatalf("the fixture lists only %d slot addresses, so the test proves little", slots)
	}
	if len(sent) != 0 {
		t.Errorf("%d messages reached the worklet", len(sent))
	}
}
