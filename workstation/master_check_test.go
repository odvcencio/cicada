package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

func masterCheckTestWAV() []byte {
	const rate = 48000
	const frames = rate / 2
	data := make([]byte, 0, frames*8)
	for i := 0; i < frames; i++ {
		value := float32(.1 * math.Sin(2*math.Pi*1000*float64(i)/rate))
		bits := math.Float32bits(value)
		data = binary.LittleEndian.AppendUint32(data, bits)
		data = binary.LittleEndian.AppendUint32(data, bits)
	}
	return append(wavFloat32Header(uint32(len(data)), rate, 2), data...)
}

func postMasterCheck(t *testing.T, client *http.Client, address, token, target string, wav []byte) (int, string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for key, value := range map[string]string{"csrf_token": token, "target_lufs": target, "ceiling_dbtp": "-1"} {
		if err := form.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	part, err := form.CreateFormFile("wav", "master.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(wav); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, address+masterCheckPath, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Origin", address)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(out)
}

func TestMasterCheckPage(t *testing.T) {
	address, client, writes := testApp(t)
	page := getPage(t, client, address+masterCheckPath)
	for _, text := range []string{"Master check", "multipart/form-data", "/studio/production", "target_lufs", "ceiling_dbtp"} {
		if !strings.Contains(page, text) {
			t.Fatalf("page missing %q", text)
		}
	}
	token := tokenFromPage(t, page)
	wav := masterCheckTestWAV()
	status, body := postMasterCheck(t, client, address, token, "-14", wav)
	if status != http.StatusOK {
		t.Fatalf("analysis status %d: %s", status, body)
	}
	for _, text := range []string{"Master analysis", "Integrated loudness", "True peak", "Safe static gain", "Mono loss", "Level over time"} {
		if !strings.Contains(body, text) {
			t.Fatalf("analysis missing %q", text)
		}
	}
	if len(*writes) != 0 {
		t.Fatalf("analysis made %d score changes", len(*writes))
	}
	if status, _ = postMasterCheck(t, client, address, "", "-14", wav); status != http.StatusForbidden {
		t.Fatalf("missing CSRF status %d", status)
	}
	if status, _ = postMasterCheck(t, client, address, token, "NaN", wav); status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid target status %d", status)
	}
	if status, body = postMasterCheck(t, client, address, token, "-14", []byte("not a wav")); status != http.StatusUnprocessableEntity || !strings.Contains(body, "invalid WAV") {
		t.Fatalf("invalid WAV status %d: %s", status, body)
	}
}
