package vocalstudio

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEosSpeech(t *testing.T) {
	for _, mode := range []string{"end", "truncated", "odd", "redirect", "stereo", "empty"} {
		t.Run(mode, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data map[string]string
				if r.Method != "POST" || r.URL.Path != "/v1/audio/speech" || json.NewDecoder(r.Body).Decode(&data) != nil || data["input"] != "Kickoff!" || data["voice"] != "test" || data["response_format"] != "pcm" {
					t.Error("wrong speech request")
					w.WriteHeader(400)
					return
				}
				if mode == "redirect" {
					http.Redirect(w, r, "/other", 307)
					return
				}
				w.Header().Set("X-Audio-Format", "pcm_s16le")
				w.Header().Set("X-Audio-Sample-Rate", "24000")
				w.Header().Set("X-Audio-Channels", "1")
				if mode == "stereo" {
					w.Header().Set("X-Audio-Channels", "2")
				}
				w.Header().Set("Trailer", "X-Eos-Speech-Status")
				w.WriteHeader(200)
				if mode != "empty" {
					w.Write([]byte{0, 128, 255, 127})
				}
				if mode == "odd" {
					w.Write([]byte{0})
				}
				if mode != "truncated" {
					w.Header().Set("X-Eos-Speech-Status", "end")
				}
			}))
			defer s.Close()
			e := Eos{uint16(s.Listener.Addr().(*net.TCPAddr).Port), "test"}
			data, err := e.Speak(context.Background(), " Kickoff! ")
			if mode == "end" {
				if err != nil || len(data) != 52 || string(data[:4]) != "RIFF" {
					t.Fatalf("bad WAV (%d bytes): %v", len(data), err)
				}
			} else if err == nil || len(data) != 0 {
				t.Fatal("accepted invalid response")
			}
		})
	}
}
func TestLocalEosConfig(t *testing.T) {
	t.Setenv("CICADA_EOS_PORT", "https://example.org")
	t.Setenv("CICADA_EOS_VOICE", "demo")
	if _, err := LocalEos(); err == nil {
		t.Fatal("accepted external endpoint")
	}
	t.Setenv("CICADA_EOS_PORT", "8080")
	e, err := LocalEos()
	if err != nil || e.Port != 8080 || e.Voice != "demo" {
		t.Fatal(e, err)
	}
	for _, line := range []string{" ", strings.Repeat("x", 361)} {
		if _, err := e.Speak(context.Background(), line); err == nil {
			t.Fatal("invalid line")
		}
	}
}
