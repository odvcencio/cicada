package runlog

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

var altDevice = Device{Backend: "tymbal", Host: "alsa", SampleRate: 44100, PeriodFrames: 512, RequestedPeriodFrames: 512, OutputLatencyMS: 20, AudioPriority: "none"}

// Studio has no device when its session starts: the start line has none, and
// the lines after SetDevice carry it.
func TestSetDeviceAfterStart(t *testing.T) {
	root := project(t)
	var clock time.Time
	e := newEnv(t, root)
	e.opts.Now = func() time.Time { return clock }
	live := NewLive(e.opts, "studio", "s1", &Score{Path: "main.cicada", Revision: "r1"}, Device{})
	clock = at("2026-12-08T10:00:00.000Z")
	live.Start()
	live.Glitch(Glitch{At: "2026-12-08T10:00:05.000Z", Source: "device_late", Count: 1}) // no device yet
	live.SetDevice(studioDevice)
	live.Glitch(Glitch{At: "2026-12-08T10:00:10.000Z", Source: "engine_overload", Count: 1, Pos: GlitchPosition{Bar: 2, Beat: 1}, TempoMilli: 120000})
	live.Glitch(Glitch{At: "2026-12-08T10:00:11.000Z", Source: "late_command", Count: 1, Device: altDevice}) // its own device wins
	clock = at("2026-12-08T10:01:00.000Z")
	live.End(SessionEnd{DurationS: 60, PlayS: 50, Glitches: 3})

	log, _ := ReadLive(projectStore(root))
	d := log.Sessions[0]
	if d.Start.Device.SampleRate != 0 {
		t.Fatalf("the start line keeps what was given: %+v", d.Start.Device)
	}
	if d.Glitch[0].Device != (Device{}) || d.Glitch[1].Device != studioDevice || d.Glitch[2].Device != altDevice || d.End.Device != studioDevice {
		t.Fatalf("lines: %+v / %+v / %+v / %+v", d.Glitch[0].Device, d.Glitch[1].Device, d.Glitch[2].Device, d.End.Device)
	}
	doc, _ := Glitches(log, GlitchQuery{})
	if doc.Session.Device == nil || *doc.Session.Device != studioDevice {
		t.Fatalf("device %+v", doc.Session.Device)
	}
	// The glitch with its own device shows as another device of the session.
	if len(doc.Session.Devices) != 1 || doc.Session.Devices[0] != altDevice {
		t.Fatalf("devices %+v", doc.Session.Devices)
	}
	text := renderString(func(b *bytes.Buffer) { RenderGlitches(b, doc, utc) })
	if !strings.Contains(text, "device tymbal (pipewire), 48000 Hz, 256 frames (5.33 ms), output latency 10.7 ms\n") ||
		!strings.Contains(text, "also seen: tymbal (alsa), 44100 Hz, 512 frames\n") || strings.Contains(text, "device unknown") {
		t.Fatalf("text:\n%s", text)
	}
	data, _ := json.Marshal(doc)
	if !strings.Contains(string(data), `"sample_rate":48000`) || !strings.Contains(string(data), `"devices":[{`) {
		t.Fatalf("json: %s", data)
	}
}

func TestSessionWithNoDeviceAnywhere(t *testing.T) {
	root := project(t)
	live := NewLive(newEnv(t, root).opts, "studio", "s1", nil, Device{})
	live.Start()
	live.Glitch(Glitch{At: "2026-12-08T10:00:05.000Z", Source: "device_late", Count: 1})
	live.End(SessionEnd{})
	log, _ := ReadLive(projectStore(root))
	doc, _ := Glitches(log, GlitchQuery{})
	text := renderString(func(b *bytes.Buffer) { RenderGlitches(b, doc, utc) })
	if doc.Session.Device != nil || len(doc.Session.Devices) != 0 || !strings.Contains(text, "device unknown\n") {
		t.Fatalf("device %+v\n%s", doc.Session.Device, text)
	}
	data, _ := json.Marshal(doc)
	if !strings.Contains(string(data), `"device":null`) || !strings.Contains(string(data), `"devices":[]`) {
		t.Fatalf("json: %s", data)
	}
}

// A session killed before its end line takes its device from a glitch line.
func TestRebuiltSessionTakesTheDeviceFromAGlitch(t *testing.T) {
	root := project(t)
	live := NewLive(newEnv(t, root).opts, "studio", "s1", nil, Device{})
	live.Start()
	live.Health(Health{At: "2026-12-08T10:00:10.000Z", WindowS: 10})
	live.SetDevice(altDevice)
	live.Glitch(Glitch{At: "2026-12-08T10:00:15.000Z", Source: "device_dropout", Count: 1})
	live.Flush(5 * time.Second) // no End: the session was killed
	log, _ := ReadLive(projectStore(root))
	doc, _ := Glitches(log, GlitchQuery{})
	if !doc.Session.Rebuilt || doc.Session.Device == nil || *doc.Session.Device != altDevice {
		t.Fatalf("%+v", doc.Session)
	}
	text := renderString(func(b *bytes.Buffer) { RenderGlitches(b, doc, utc) })
	if !strings.Contains(text, "device tymbal (alsa), 44100 Hz, 512 frames (11.61 ms), output latency 20.0 ms\n") {
		t.Fatalf("text:\n%s", text)
	}
}

// A start line that has a device decides the session's device; a later change
// shows under devices. The latest of the later lines decides when the start
// has none.
func TestDeviceChangeDuringASession(t *testing.T) {
	root := project(t)
	live := NewLive(newEnv(t, root).opts, "studio", "s1", nil, studioDevice)
	live.Start()
	live.SetDevice(altDevice)
	live.Glitch(Glitch{At: "2026-12-08T10:00:05.000Z", Source: "device_late", Count: 1})
	live.End(SessionEnd{})
	log, _ := ReadLive(projectStore(root))
	doc, _ := Glitches(log, GlitchQuery{})
	if *doc.Session.Device != studioDevice || len(doc.Session.Devices) != 1 || doc.Session.Devices[0] != altDevice {
		t.Fatalf("start device set: %+v %+v", doc.Session.Device, doc.Session.Devices)
	}

	root2 := project(t)
	live2 := NewLive(newEnv(t, root2).opts, "studio", "s2", nil, Device{})
	live2.Start()
	live2.SetDevice(studioDevice)
	live2.Glitch(Glitch{At: "2026-12-08T10:00:05.000Z", Source: "device_late", Count: 1})
	live2.SetDevice(altDevice)
	live2.Glitch(Glitch{At: "2026-12-08T10:00:06.000Z", Source: "device_late", Count: 1})
	live2.Flush(5 * time.Second)
	log2, _ := ReadLive(projectStore(root2))
	doc2, _ := Glitches(log2, GlitchQuery{})
	if *doc2.Session.Device != altDevice || len(doc2.Session.Devices) != 1 || doc2.Session.Devices[0] != studioDevice {
		t.Fatalf("start device empty: %+v %+v", doc2.Session.Device, doc2.Session.Devices)
	}
}

// A health line may carry a device; nothing requires it.
func TestHealthDeviceIsOptional(t *testing.T) {
	root := project(t)
	live := NewLive(newEnv(t, root).opts, "studio", "s1", nil, Device{})
	live.Health(Health{At: "2026-12-08T10:00:10.000Z", WindowS: 10})
	live.Health(Health{At: "2026-12-08T10:00:20.000Z", WindowS: 10, Device: &altDevice})
	live.Flush(5 * time.Second)
	lines := readLines(t, projectStore(root).File(LiveFile))
	if strings.Contains(string(lines[0]), `"device"`) || !strings.Contains(string(lines[1]), `"device":{`) {
		t.Fatalf("lines:\n%s\n%s", lines[0], lines[1])
	}
	log, _ := ReadLive(projectStore(root))
	doc, _ := Glitches(log, GlitchQuery{})
	if doc.Session.Device == nil || *doc.Session.Device != altDevice {
		t.Fatalf("device %+v", doc.Session.Device)
	}
}

// SetDevice is safe from the watcher goroutine while others write.
func TestSetDeviceIsSafeFromManyGoroutines(t *testing.T) {
	root := project(t)
	live := NewLive(newEnv(t, root).opts, "studio", "s1", nil, Device{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for n := 0; n < 100; n++ {
				if i%2 == 0 {
					live.SetDevice(studioDevice)
				} else {
					live.Glitch(Glitch{Source: "device_late", Count: 1})
				}
			}
		}(i)
	}
	wg.Wait()
	live.End(SessionEnd{})
}
