package notation

import (
	"strings"
	"testing"
)

const busSendScoreTail = "\npattern p { c3 . }\nscene main { lead = p }\nsong { main }\n"

func busSendDiagnostics(t *testing.T, body string) []Diagnostic {
	t.Helper()
	s, ds := Parse([]byte("cicada 2\n" + body + busSendScoreTail))
	if s == nil {
		t.Fatalf("parse failed: %+v", ds)
	}
	return append(ds, Validate(s)...)
}

func TestSendsToBusesAndBusMuteValidate(t *testing.T) {
	for name, body := range map[string]string{
		"track send":         "bus room {}\ntrack lead acid { send room = -12dB }",
		"track pre send":     "bus room {}\ntrack lead acid { send room = -9dB pre }",
		"bus send":           "bus room {}\nbus drums { send room = -15dB }\ntrack lead acid { out = drums }",
		"unitless level":     "bus room {}\ntrack lead acid { send room = 0.5 }",
		"send to non-out":    "bus room {}\nbus other {}\ntrack lead acid { out = other send room = -6dB }",
		"bus mute":           "bus room { mute = on }\ntrack lead acid { out = room }",
		"send and delay":     "fx echo delay { time = 1/8 }\nbus room {}\ntrack lead acid { send room = -6dB send echo = 0.2 }",
		"send chain forward": "bus a {}\nbus b { send a = -6dB }\nbus c { send b = -6dB }\ntrack lead acid { out = c }",
	} {
		if ds := busSendDiagnostics(t, body); len(ds) != 0 {
			t.Errorf("%s: unexpected diagnostics %+v", name, ds)
		}
	}
}

func TestSendsToBusesRefusals(t *testing.T) {
	for _, tc := range []struct{ name, body, code, text string }{
		{"to music", "track lead acid { send music = -6dB }", "CICADA-UNSUPPORTED", "send to bus music is not implemented"},
		{"to sfx", "track lead acid { send sfx = -6dB }", "CICADA-UNSUPPORTED", "send to bus sfx is not implemented"},
		{"unknown target", "track lead acid { send nowhere = -6dB }", "CICADA-REFERENCE", "unknown effect or bus nowhere"},
		{"track sends to its out", "bus room {}\ntrack lead acid { out = room send room = -6dB }", "CICADA-ROUTE", "which is also its out"},
		{"bus sends to itself", "bus room { send room = -6dB }\ntrack lead acid { out = room }", "CICADA-ROUTE", "cannot send to itself"},
		{"out and send cycle", "bus a { out = b }\nbus b { send a = -6dB }\ntrack lead acid { out = a }", "CICADA-ROUTE", "forms a cycle involving"},
		{"send cycle", "bus a { send b = -6dB }\nbus b { send a = -6dB }\ntrack lead acid { out = a }", "CICADA-ROUTE", "send routing forms a cycle involving"},
		{"duplicate send", "bus room {}\ntrack lead acid { send room = -6dB send room = -3dB }", "CICADA-DUPLICATE", "duplicate mixer setting send.room"},
		{"level too loud", "bus room {}\ntrack lead acid { send room = 3dB }", "CICADA-PARAM", "send level"},
		{"level above one", "bus room {}\ntrack lead acid { send room = 1.5 }", "CICADA-PARAM", "send level"},
		{"bus level too low", "bus room {}\nbus drums { send room = -80dB }\ntrack lead acid { out = drums }", "CICADA-PARAM", "send level"},
		{"bus mute value", "bus room { mute = maybe }\ntrack lead acid { out = room }", "CICADA-PARAM", "mute must be on or off"},
		{"bus sends to its out", "bus room {}\nbus drums { out = room send room = -6dB }\ntrack lead acid { out = drums }", "CICADA-ROUTE", "which is also its out"},
		{"level off and mute", "bus room { level = off mute = on }\ntrack lead acid { out = room }", "CICADA-PARAM", "level = off and mute = on"},
		{"bus solo", "bus room { solo = on }\ntrack lead acid { out = room }", "CICADA-UNSUPPORTED", "solo is not implemented"},
	} {
		found := false
		for _, d := range busSendDiagnostics(t, tc.body) {
			if d.Code == tc.code && strings.Contains(d.Message, tc.text) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: want %s containing %q, got %+v", tc.name, tc.code, tc.text, busSendDiagnostics(t, tc.body))
		}
	}
}
