package buildinfo

import (
	"runtime/debug"
	"testing"
)

func reader(version string, settings ...debug.BuildSetting) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: version}, Settings: settings}, true
	}
}

func TestResolveFallbackOrder(t *testing.T) {
	rev := debug.BuildSetting{Key: "vcs.revision", Value: "abc123"}
	mod := debug.BuildSetting{Key: "vcs.modified", Value: "true"}
	cases := []struct {
		name    string
		linked  string
		read    func() (*debug.BuildInfo, bool)
		version string
		rev     string
		dirty   bool
	}{
		{"linked wins", "v1.2.3", reader("v9.9.9", rev, mod), "v1.2.3", "abc123", true},
		{"module version", "", reader("v0.4.0", rev), "v0.4.0", "abc123", false},
		{"devel falls to dev", "", reader("(devel)", rev), "dev", "abc123", false},
		{"no build info", "", func() (*debug.BuildInfo, bool) { return nil, false }, "dev", "", false},
		{"nil reader", "", nil, "dev", "", false},
	}
	for _, c := range cases {
		got := Resolve(c.linked, c.read)
		if got.Version != c.version || got.Revision != c.rev || got.Modified != c.dirty || got.SoundRevision != SoundRevision || got.Go == "" {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
}
