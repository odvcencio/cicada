package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/edition"
	"m31labs.dev/cicada/internal/appdirs"
)

// A launch has its own credential. Never put the workstation's bearer token,
// an agent credential or a browser startup URL in a project or a tool result.
type studioAgentSession struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

func (s studioAgentSession) identity() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s.Token)))
}

func studioAgentDir(score string) (string, error) {
	root, err := appdirs.CacheDir()
	if err != nil {
		return "", err
	}
	dir, err := filepath.Abs(filepath.Dir(score))
	if err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	// Keep the entry filename. Two scores may share a directory or symlink
	// to the same source but use different project manifests.
	id := sha256.Sum256([]byte(filepath.Join(dir, filepath.Base(score))))
	return filepath.Join(root, "studio-agents", hex.EncodeToString(id[:])), nil
}

// serveStudioAgent shares the private loopback listener, not the browser
// login or the full workstation API. Only these domain commands are reachable
// with the separate per-launch credential.
func serveStudioAgent(score string, addr net.Addr, child, domain http.Handler) (http.Handler, func(), error) {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || !tcp.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		return nil, nil, errors.New("Studio agents require a private loopback listener")
	}
	routes := http.NewServeMux()
	for _, route := range []string{
		"GET /api/workspace", "GET /api/transport", "GET /api/health",
		"POST /api/transport", "POST /api/sound", "POST /api/undo", "POST /api/redo",
		"POST /api/files/check",
		"POST /api/intents", "POST /api/create/starter", "POST /api/create/shape",
		"POST /api/create/progression", "POST /api/create/polish",
	} {
		routes.Handle(route, domain)
	}
	agent, token, err := privateStudioService(routes)
	if err != nil {
		return nil, nil, err
	}
	session := studioAgentSession{Port: tcp.Port, Token: token}
	dir, err := studioAgentDir(score)
	if err != nil {
		return nil, nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, err
	}
	f, err := os.CreateTemp(dir, "launch-*")
	if err != nil {
		return nil, nil, err
	}
	name := f.Name() + ".json"
	err = json.NewEncoder(f).Encode(session)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), name)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return nil, nil, err
	}
	identity := session.identity()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == "/api/agent" {
			// Confirm the listener still belongs to this launch before a client
			// sends a credential or a score edit to a potentially recycled port.
			w.Header().Set("X-Cicada-Session", identity)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Header.Get("X-Cicada-Client") == "agent" {
			agent.ServeHTTP(w, r)
			return
		}
		child.ServeHTTP(w, r)
	}), func() { _ = os.Remove(name) }, nil
}

type studioTarget struct {
	StudioURL string `json:"studio_url"`
	Score     string `json:"score"`
}

type studioConnection struct {
	*url.URL
	token string
}

func (c studioConnection) publicURL() string {
	if c.token != "" {
		return ""
	}
	return c.String()
}

func (t studioTarget) connect() (studioConnection, string, error) {
	if t.StudioURL != "" {
		if t.Score != "" {
			return studioConnection{}, "usage", errors.New("give score or studio_url, not both")
		}
		u, err := validateLoopbackStudioURL(t.StudioURL)
		return studioConnection{URL: u}, "invalid_studio_url", err
	}
	score := t.Score
	if score == "" {
		score = "main.cicada"
		root, err := os.OpenRoot(".")
		if err != nil {
			return studioConnection{}, "invalid_project", err
		}
		data, err := root.ReadFile("cicada.mod")
		root.Close()
		if err == nil {
			manifest, err := edition.ParseProjectManifest(data)
			if err != nil {
				return studioConnection{}, "invalid_project", err
			}
			if manifest.Entry != "" {
				score = manifest.Entry
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return studioConnection{}, "invalid_project", err
		}
	}
	if err := mcpPath(score, ".cicada"); err != nil {
		return studioConnection{}, "path_outside_root", err
	}
	dir, err := studioAgentDir(score)
	if err != nil {
		return studioConnection{}, "studio_unreachable", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return studioConnection{}, "studio_unreachable", err
	}
	var found studioConnection
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		var s studioAgentSession
		if err != nil || json.Unmarshal(data, &s) != nil || len(s.Token) != 64 || s.Port < 1 || s.Port > 65535 {
			continue
		}
		if _, err = hex.DecodeString(s.Token); err != nil {
			continue
		}
		u := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port))}
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String()+"/api/agent", nil)
		if err != nil {
			return studioConnection{}, "studio_unreachable", err
		}
		res, err := studioBridgeClient().Do(req)
		if err != nil {
			continue
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNoContent || res.Header.Get("X-Cicada-Session") != s.identity() {
			continue
		}
		if found.URL != nil {
			return studioConnection{}, "multiple_studios", fmt.Errorf("more than one Studio is open for %q; keep one open to select it", score)
		}
		found = studioConnection{URL: u, token: s.Token}
	}
	if ctx.Err() != nil {
		return studioConnection{}, "studio_unreachable", ctx.Err()
	}
	if found.URL == nil {
		return studioConnection{}, "studio_unreachable", fmt.Errorf("no local Studio session for %q; open that score in Studio under the same user profile", score)
	}
	return found, "", nil
}

// Validate at both edges. A holder of the launch credential can also make
// requests directly, without passing through the MCP argument decoder.
func validateAgentTransport(in studioTransportInput) error {
	want := studioTransportInput{Action: in.Action, Revision: in.Revision}
	switch in.Action {
	case "play", "pause", "stop", "home":
	case "macro":
		if in.Macro == "" || len(in.Macro) > 64 || in.Revision == "" || in.Value == nil || *in.Value < 0 || *in.Value > 1 {
			return errors.New("macro requires revision, a macro name and a value from 0 to 1")
		}
		want.Macro, want.Value = in.Macro, in.Value
	case "launch":
		if in.Scene == "" || in.Revision == "" {
			return errors.New("launch requires scene and revision from studio_status")
		}
		want.Scene = in.Scene
	case "slot":
		if in.Track == "" || in.Pattern == "" || in.Revision == "" {
			return errors.New("slot requires track, pattern and revision from studio_status")
		}
		want.Track, want.Pattern = in.Track, in.Pattern
	case "loop":
		if in.Start == "" || in.End == "" || in.Revision == "" {
			return errors.New("loop requires start, end and revision from studio_status")
		}
		want.Start, want.End = in.Start, in.End
	default:
		return errors.New("action must be play, pause, stop, home, launch, slot, loop or macro")
	}
	if in != want {
		return fmt.Errorf("unexpected arguments for %s", in.Action)
	}
	return nil
}

// A saved edit can still be waiting for the next bar. Avoid sending a
// gesture intended for the new mappings to the previous playing score.
func (t *studioTransport) setAgentMacro(source []byte, name string, value float32) (string, error) {
	fingerprint, err := playSourceHashBytes(t.path, source)
	if err != nil {
		return "score_unavailable", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.playing || t.stream == nil {
		return "not_playing", errors.New("start Studio playback before moving a macro")
	}
	if t.last != fingerprint || t.pending {
		return "revision_mismatch", errors.New("wait for the playing score to catch up and refresh studio_status")
	}
	if err := t.stream.SetMacro(name, value); err != nil {
		return "macro_unavailable", err
	}
	return "", nil
}
