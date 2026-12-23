package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

func TestBrowserAdditionalMacroTarget(t *testing.T) {
	source := `cicada 2
track lead acid {}
master { level = -3dB }
live {
  macro lift -> lead.cutoff 300Hz..2kHz
  macro lift -> master.level -3dB..-6dB
}
pattern line { 1 . 3 . }
scene main { lead = line }
song { main }
`
	score, ds := notation.Parse([]byte(source))
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	p, ds := project.FromScore(score)
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	diagnostics, kinds := portableFeatureRefusals(p)
	if !kinds[featureMasterLevel] || len(diagnostics) != 1 || !strings.Contains(diagnostics[0].Message, "macro lift moves master.level") {
		t.Fatalf("missing refusal for the second destination: %v", diagnostics)
	}
}

// Every portable refusal is listed, not just the first the image hits.
func TestPortableFeatureRefusalsListsEveryBlocker(t *testing.T) {
	source := "cicada 2\ntempo 120\nfx echo tape { time = 1/8 }\ntrack lead acid { send echo = 0.2 }\ntrack beat drums {}\n" +
		"pattern line acid { 1 . 3 . }\npattern hits drums humanize = 6 { bd: x... x... }\npattern spare drums humanize = 9 { bd: x... }\n" +
		"scene main { lead = line beat = hits }\nsong { main }\n"
	score, ds := notation.Parse([]byte(source))
	if score == nil {
		t.Fatalf("parse: %+v", ds)
	}
	p, ds := project.FromScore(score)
	if p == nil {
		t.Fatalf("compile: %+v", ds)
	}
	var messages []string
	diagnostics, _ := portableFeatureRefusals(p)
	for _, d := range diagnostics {
		messages = append(messages, d.Message)
	}
	text := strings.Join(messages, "\n")
	if len(messages) != 2 || !strings.Contains(text, "effect echo is a tape echo") || !strings.Contains(text, "pattern hits uses humanize = 6") {
		t.Fatalf("want the tape echo and the played humanize pattern, got:\n%s", text)
	}
	if strings.Contains(text, "spare") {
		t.Fatalf("an unplayed pattern was reported:\n%s", text)
	}
}

// A score whose only portable problem is a tape echo reports it once: the
// image encoder's own refusal of the same feature is not printed again.
func TestBrowserCheckReportsAFeatureOnce(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/main.cicada"
	source := "cicada 2\ntempo 120\nfx echo tape { time = 1/8 }\ntrack lead acid { send echo = 0.2 }\npattern line acid { 1 . 3 . }\nscene main { lead = line }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	err := checkCommand([]string{"--profile", "browser", path}, &stdout, &stderr)
	if err == nil || err.Error() != "1 error(s) across 1 score(s)" || strings.Count(stderr.String(), "tape echo") != 1 {
		t.Fatalf("want the tape echo reported once: %v\n%s", err, stderr.String())
	}
}

// A portable image holds one reverb return until image version 19. The
// browser check names each later reverb at once, and the encoder's own
// refusal of the same feature is not printed again.
func TestBrowserCheckNamesEachExtraReverbReturn(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/main.cicada"
	source := "cicada 2\ntempo 120\nfx tank reverb { decay = 4800ms }\nfx room reverb { decay = 700ms }\nfx plate reverb {}\n" +
		"track lead acid { send tank = 0.2 send room = 0.3 }\npattern line acid { 1 . 3 . }\nscene main { lead = line }\nsong { main }\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := checkCommand([]string{path}, &stdout, &stderr); err != nil {
		t.Fatalf("the desktop profile plays every reverb return: %v\n%s", err, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	err := checkCommand([]string{"--profile", "browser", path}, &stdout, &stderr)
	text := stderr.String()
	if err == nil || err.Error() != "2 error(s) across 1 score(s)" {
		t.Fatalf("want one refusal per extra reverb: %v\n%s", err, text)
	}
	for _, want := range []string{"effect room is reverb return 2 of 3", "effect plate is reverb return 3 of 3", "image version 19"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	// The encoder's own refusal says "this score routes more (room, plate)".
	if strings.Contains(text, "tank is reverb return") || strings.Contains(text, "this score routes more") {
		t.Fatalf("the first reverb or the encoder's refusal was reported:\n%s", text)
	}
}

func TestBrowserFeaturesEchoHighpass(t *testing.T) {
	for _, kind := range []string{"delay", "tape"} {
		t.Run(kind, func(t *testing.T) {
			source := "cicada 2\ntempo 120\nfx echo " + kind + " { highpass = 300Hz }\ntrack lead acid { send echo = 0.2 }\npattern line { 1 . }\nscene main { lead = line }\nsong { main }\n"
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatal("accepted highpass")
			}
			if !strings.Contains(stderr.String(), "effect echo sets highpass") {
				t.Fatalf("missing highpass: %s", stderr.String())
			}
		})
	}
}

func TestBrowserFeaturesMultibandAndPhaser(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
	}{
		{
			name: "track-multiband",
			src:  "cicada 2\nfx glue multiband {}\ntrack lead acid { insert = glue }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n",
			want: "multiband compressor",
		},
		{
			name: "master-multiband",
			src:  "cicada 2\nfx glue multiband {}\ntrack lead acid {}\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\nmaster { insert = glue }\n",
			want: "multiband compressor",
		},
		{
			name: "track-phaser",
			src:  "cicada 2\nfx swish phaser {}\ntrack lead acid { insert = swish }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n",
			want: "phaser",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check failed: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatalf("expected --profile browser to reject %s", tc.name)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("expected %q in stderr, got:\n%s", tc.want, stderr.String())
			}
		})
	}

	// Importing std/fx without routing ott-glue or stereo-phaser must pass browser profile.
	lib, err := project.InspectLibrary(t.TempDir(), "std/fx")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/cicada.mod", []byte("project browser-std-fx\ncicada 2\nentry \"main.cicada\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/cicada.sum", []byte("std/fx std sha256:"+lib.SHA256+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := "cicada 2\nimport \"std/fx\"\ntrack lead acid { insert = fx.warm-drive }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"
	path := dir + "/main.cicada"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("expected --profile browser to allow unused std/fx multiband/phaser: %v\n%s", err, stderr.String())
	}
}

func TestBrowserFeaturesWavetableAndGranular(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
	}{
		{
			name: "wavetable-track",
			src:  "cicada 2\ntrack lead wavetable { table = reese morph = 0.4 }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n",
			want: "wavetable synthesis",
		},
		{
			name: "granular-track",
			src:  "cicada 2\ntrack pad granular { source = shimmer density = 20 }\npattern p { c4 . }\nscene main { pad = p }\nsong { main }\n",
			want: "granular synthesis",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check failed: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatalf("expected --profile browser to reject %s", tc.name)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("expected %q in stderr, got:\n%s", tc.want, stderr.String())
			}
		})
	}

	// Importing std/presets without instantiating wt-* or gran-* must pass browser profile.
	lib, err := project.InspectLibrary(t.TempDir(), "std/presets")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/cicada.mod", []byte("project browser-std-presets\ncicada 2\nentry \"main.cicada\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/cicada.sum", []byte("std/presets std sha256:"+lib.SHA256+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := "cicada 2\nimport \"std/presets\"\ntrack lead presets.acid-squelch {}\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"
	path := dir + "/main.cicada"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err != nil {
		t.Fatalf("expected --profile browser to allow unused std/presets wavetable/granular: %v\n%s", err, stderr.String())
	}
}

func TestBrowserFeaturesProMixV5(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
	}{
		{
			name: "nested-group-buses",
			src:  "cicada 2\nbus drums { out = master }\nbus kick_bus { out = drums }\ntrack kick acid { out = kick_bus }\npattern p { c2 . }\nscene main { kick = p }\nsong { main }\n",
			want: "nested bus-to-bus submix routing",
		},
		{
			name: "procedural-convolution-ir",
			src:  "cicada 2\nfx space convolution { preset = hall mix = 0.2 }\ntrack lead acid {}\nmaster { insert = space }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n",
			want: "procedural convolution IR",
		},
		{
			name: "dynamic-eq-track",
			src:  "cicada 2\nfx deq eq { dyn_thresh = -24dB dyn_range = -6dB }\ntrack lead acid { insert = deq }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n",
			want: "dynamic EQ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir() + "/main.cicada"
			if err := os.WriteFile(path, []byte(tc.src), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, stderr bytes.Buffer
			if err := checkCommand([]string{path}, &out, &stderr); err != nil {
				t.Fatalf("desktop check failed: %v\n%s", err, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			if err := checkCommand([]string{"--profile", "browser", path}, &out, &stderr); err == nil {
				t.Fatalf("expected --profile browser to reject %s", tc.name)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("expected %q in stderr, got:\n%s", tc.want, stderr.String())
			}
		})
	}

	// Static single-band EQ still passes browser profile cleanly.
	staticPath := t.TempDir() + "/main.cicada"
	staticSrc := "cicada 2\nfx seq eq { type = peak frequency = 1000Hz q = 1 gain = 3dB }\ntrack lead acid { insert = seq }\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"
	if err := os.WriteFile(staticPath, []byte(staticSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := checkCommand([]string{"--profile", "browser", staticPath}, &out, &stderr); err != nil {
		t.Fatalf("expected static single-band EQ to pass browser profile: %v\n%s", err, stderr.String())
	}
}
