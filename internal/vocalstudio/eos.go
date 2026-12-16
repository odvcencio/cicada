package vocalstudio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/host/recording"
)

// Eos is the host's fixed loopback speech service. Neither the project nor
// browser clients can select an endpoint, adapter or voice.
type Eos struct {
	Port  uint16
	Voice string
}

func LocalEos() (Eos, error) {
	port, err := strconv.ParseUint(os.Getenv("CICADA_EOS_PORT"), 10, 16)
	voice := strings.TrimSpace(os.Getenv("CICADA_EOS_VOICE"))
	if err != nil || port == 0 || voice == "" {
		return Eos{}, fmt.Errorf("set CICADA_EOS_PORT and CICADA_EOS_VOICE before starting Studio")
	}
	return Eos{uint16(port), voice}, nil
}

// Speak returns an importable mono WAV only after Eos signals a natural stop.
func (e Eos) Speak(ctx context.Context, text string) ([]byte, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 360 {
		return nil, fmt.Errorf("enter one line of 1–360 bytes")
	}
	if e.Port == 0 || e.Voice == "" {
		return nil, fmt.Errorf("configure the local Eos voice first")
	}
	body, err := json.Marshal(map[string]string{"voice": e.Voice, "input": text, "response_format": "pcm"})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/v1/audio/speech", e.Port), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 4 * time.Minute, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("local Eos speech unavailable: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("Eos returned %s. Check the voice name and --open-text", res.Status)
	}
	if res.Header.Get("X-Audio-Format") != "pcm_s16le" || res.Header.Get("X-Audio-Sample-Rate") != "24000" || res.Header.Get("X-Audio-Channels") != "1" {
		return nil, fmt.Errorf("expected mono 24 kHz Eos PCM")
	}
	const limit = 24000 * 2 * 60
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > limit || len(data)%2 != 0 || res.Trailer.Get("X-Eos-Speech-Status") != "end" {
		return nil, fmt.Errorf("incomplete Eos take. Try a shorter phrase")
	}
	pcm := make([]float32, len(data)/2)
	for i := range pcm {
		pcm[i] = float32(int16(binary.LittleEndian.Uint16(data[i*2:]))) / 32768
	}
	return recording.EncodeWAV(pcm, 24000), nil
}
