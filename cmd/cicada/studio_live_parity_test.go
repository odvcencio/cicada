package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"m31labs.dev/cicada/host/liveplay"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel"
)

// liveParitySetup builds a Studio whose transport is already playing the
// given score, on the surviving domain routes (no qualification sockets).
func liveParitySetup(t *testing.T, source string) (*studio, *liveplay.Player, http.Handler) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "score.cicada")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := compileLiveScore(path)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := liveplay.New(initial, liveSampleRate)
	if err != nil {
		t.Fatal(err)
	}
	s.transport.stream, s.transport.playing = stream, true
	return s, stream, s.domainRoutes()
}

// livePoster drives POST /api/live with a single owner lease and strictly
// increasing sequences, the surviving control path for audio messages.
type livePoster struct {
	handler http.Handler
	owner   string
	seq     uint64
}

func newLivePoster(handler http.Handler) *livePoster {
	return &livePoster{handler: handler, owner: "live-parity-owner-01"}
}

func (p *livePoster) post(t *testing.T, messages ...audioClientMessage) *httptest.ResponseRecorder {
	t.Helper()
	p.seq++
	return studioCall(t, p.handler, "/api/live", studioLiveRequest{
		Owner: p.owner, Sequence: p.seq, Messages: messages,
	})
}

func (p *livePoster) release(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	p.seq++
	return studioCall(t, p.handler, "/api/live", studioLiveRequest{
		Owner: p.owner, Sequence: p.seq, Release: true,
	})
}

func liveParamMessage(address string, value float64) audioClientMessage {
	raw, _ := json.Marshal(value)
	return audioClientMessage{Type: "param", Address: address, Value: raw}
}

func liveToggleMessage(kind, track string, on bool) audioClientMessage {
	return audioClientMessage{Type: kind, Track: track, On: &on}
}

func requireLiveError(t *testing.T, response *httptest.ResponseRecorder, want int, substrings ...string) {
	t.Helper()
	if response.Code != want {
		t.Fatalf("live control status %d, want %d: %s", response.Code, want, response.Body.String())
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, want := range substrings {
		if !strings.Contains(body.Error, want) {
			t.Fatalf("live error %q does not contain %q", body.Error, want)
		}
	}
}

func requireLiveOK(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if response.Code != http.StatusOK {
		t.Fatalf("live control status %d, want 200: %s", response.Code, response.Body.String())
	}
}

// The surviving /api/live lease checks stay exact without the audio socket:
// an invalid note identity and malformed owner/sequence are named, a stale
// replay conflicts, and release closes the lease so nothing can restart it.
func TestLiveParityLiveLeaseIdentityAndRelease(t *testing.T) {
	s, _, handler := liveParitySetup(t, studioScore)
	defer s.transport.close()
	post := newLivePoster(handler)

	note, velocity := 60, 90
	on := true
	invalidIdentity := audioClientMessage{
		Type: "note", Track: "bass", Note: &note, Velocity: &velocity, On: &on,
		NoteID: float64(70001),
	}
	requireLiveError(t, post.post(t, invalidIdentity), http.StatusUnprocessableEntity, "note identity")

	// Malformed lease requests are refused before any lease exists.
	if response := studioCall(t, handler, "/api/live", studioLiveRequest{
		Owner: "short", Sequence: 1, Release: true,
	}); response.Code != http.StatusBadRequest {
		t.Fatalf("short owner status %d: %s", response.Code, response.Body.String())
	}
	if response := studioCall(t, handler, "/api/live", studioLiveRequest{
		Owner: post.owner, Sequence: 0, Release: true,
	}); response.Code != http.StatusBadRequest {
		t.Fatalf("zero sequence status %d: %s", response.Code, response.Body.String())
	}

	held := invalidIdentity
	held.NoteID = float64(7)
	requireLiveOK(t, post.post(t, held))
	lease := s.liveControls.leases[post.owner]
	if lease == nil || len(lease.Notes) != 1 || lease.Closed {
		t.Fatalf("held note lease = %+v", lease)
	}
	// Replaying the same sequence is stale.
	stale := studioCall(t, handler, "/api/live", studioLiveRequest{
		Owner: post.owner, Sequence: post.seq, Messages: []audioClientMessage{held},
	})
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale sequence status %d: %s", stale.Code, stale.Body.String())
	}

	requireLiveOK(t, post.release(t))
	lease = s.liveControls.leases[post.owner]
	if !lease.Closed || len(lease.Notes) != 0 {
		t.Fatalf("released lease = %+v", lease)
	}
	// Release is cleanup, not a pause: the closed lease refuses new notes.
	requireLiveError(t, post.post(t, held), http.StatusConflict, "mount has ended")
}

// Effect previews survive on the GET /api/live upgrade: a preview-set for an
// insert slot becomes the heard override and preview-end cancels it, while a
// cross-origin upgrade is refused before either.
func TestLiveParityLiveUpgradePreviewsEffectInsert(t *testing.T) {
	source := strings.Replace(studioScore, "track bass acid {}",
		"fx tone eq {}\nfx sweep eq { type = lowpass frequency = 9kHz }\ntrack bass acid { insert = tone -> sweep }", 1)
	path := filepath.Join(t.TempDir(), "score.cicada")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := newStudio(path)
	if err != nil {
		t.Fatal(err)
	}
	s.transport.audioNull = true
	if err := s.transport.start(); err != nil {
		t.Fatal(err)
	}
	defer s.transport.close()
	defer s.transport.stream.Close()

	server := httptest.NewServer(s.domainRoutes())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/live"
	_, response, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"https://outside.example"}},
	})
	if err == nil || response == nil || response.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin live upgrade: response=%v err=%v", response, err)
	}
	connection, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.CloseNow()

	row := paramdefs.InsertSlotID(1, 0)
	id, ok := kernel.FindParam(row)
	if !ok {
		t.Fatalf("no kernel row %s", row)
	}
	stream := s.transport.stream
	write := func(message string) {
		t.Helper()
		if err := connection.Write(ctx, websocket.MessageText, []byte(message)); err != nil {
			t.Fatal(err)
		}
	}
	write(fmt.Sprintf(`{"type":"preview-set","entity":"track:bass","param":%q,"effect":"sweep","value":3000}`, row))
	deadline := time.Now().Add(3 * time.Second)
	for {
		if value, active := stream.OverrideValue(0, id); active && value == 3000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("insert preview never became the active override")
		}
		time.Sleep(10 * time.Millisecond)
	}
	write(fmt.Sprintf(`{"type":"preview-end","entity":"track:bass","param":%q,"commit":false}`, row))
	for {
		if _, active := stream.OverrideValue(0, id); !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled insert preview stayed active")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
