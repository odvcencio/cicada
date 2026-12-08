package browsercontrol

import (
	"testing"

	"m31labs.dev/cicada/host/demopolicy"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// Portable kernels have no live master level, so the controller must not
// register master.level, while an ordinary live address stays registered.
func TestMasterLevelIsNotARegisteredLiveParameter(t *testing.T) {
	score, diagnostics := notation.Parse([]byte(silentScore + "master { level = -6dB }\n"))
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
	found := false
	for _, address := range project.ParamAddresses(p) {
		found = found || address.Address == "master.level"
	}
	if !found {
		t.Fatal("the fixture has no master.level address, so the test proves nothing")
	}
	cfg, err := project.CompileEngine(p, 48000, 128)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(p, cfg, demopolicy.PublicDemo(), func([]byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.params["master.level"]; ok {
		t.Fatal("master.level is registered for a portable kernel")
	}
	if _, ok := c.params["bass.cutoff"]; !ok {
		t.Fatal("a normal live address is no longer registered")
	}
}
