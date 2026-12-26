package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/internal/paramdefs"
	"m31labs.dev/cicada/kernel/fx/vocoder"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/workstation/control"
)

type backend struct {
	url      *url.URL
	client   *http.Client
	token    string
	wsMu     sync.Mutex
	wsETag   string
	wsCached workspace
}

// withTimeout shares the transport and credentials for one request. The
// workspace cache and its mutex belong to the original backend.
func (b *backend) withTimeout(timeout time.Duration) *backend {
	client := *b.client
	client.Timeout = timeout
	return &backend{url: b.url, client: &client, token: b.token}
}

func newBackend(address string) (*backend, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("audio service must be a loopback HTTP origin")
	}
	host := u.Hostname()
	if host != "localhost" && (net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback()) {
		return nil, fmt.Errorf("audio service must be a loopback HTTP origin")
	}
	return &backend{url: u, client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, token: os.Getenv("CICADA_BACKEND_TOKEN")}, nil
}

type backendError struct {
	Status  int
	Message string
	Data    json.RawMessage
	// Outcome and Code are the core's contract classification of the
	// reply (committed/refused/unknown/conflict), when it sends one.
	Outcome string
	Code    string
}

type expectedProjectSourcesKey struct{}
type renderCompareTimeoutKey struct{}
type ifNoneMatchKey struct{}

func (e *backendError) Error() string { return e.Message }

// writePreconditions are the four contract fields every core write
// carries (writeid-contract.md): request_id, revision, source_revision
// and generation. They come from the workspace state the action read —
// never from a fresh read at send time — and travel in the context so
// one logical write keeps one identity across its resends.
type writePreconditions struct {
	Revision       string
	SourceRevision string
	Generation     string
	RequestID      string
}

type writePreconditionsKey struct{}

// withWritePreconditions captures the preconditions an action read.
// A workspace that reports no generation is at generation "0" (the
// contract's value for a project that has none), so an empty generation
// is normalized here, at capture time.
func withWritePreconditions(ctx context.Context, revision, sourceRevision, generation string) context.Context {
	if generation == "" {
		generation = "0"
	}
	return context.WithValue(ctx, writePreconditionsKey{}, writePreconditions{
		Revision: revision, SourceRevision: sourceRevision, Generation: generation,
	})
}

// withWriteRequestID pins the request identity of a resend (a saved
// capture accept) on ctx, preserving any captured preconditions.
func withWriteRequestID(ctx context.Context, requestID string) context.Context {
	pre, _ := ctx.Value(writePreconditionsKey{}).(writePreconditions)
	pre.RequestID = requestID
	return context.WithValue(ctx, writePreconditionsKey{}, pre)
}

func writePreconditionsFrom(ctx context.Context) (writePreconditions, bool) {
	pre, ok := ctx.Value(writePreconditionsKey{}).(writePreconditions)
	return pre, ok
}

// newWriteRequestID mints one logical write's identity: 128 random bits
// as 32 lowercase hex characters (edit.ValidRequestID's form).
func newWriteRequestID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// writeUnknownError reports a write whose outcome could not be
// confirmed: enough identical resends were lost that the workstation
// cannot say whether the core committed. The browser reads it as
// "not confirmed yet" — never as a refusal.
type writeUnknownError struct {
	Path      string
	RequestID string
	Err       error
}

func (e *writeUnknownError) Error() string {
	return fmt.Sprintf("write to %s outcome unknown: the reply was lost and the result is not confirmed yet (request_id %s): %v", e.Path, e.RequestID, e.Err)
}

func (e *writeUnknownError) Unwrap() error { return e.Err }

// maxWriteAttempts bounds one logical write: the first send plus up to
// three identical resends with backoff (the contract's agent rule).
const maxWriteAttempts = 4

// writeRetryBackoff is the resend delay before attempt+1; tests may
// lower it, production keeps the rising delays.
var writeRetryBackoff = func(attempt int) time.Duration {
	return 200 * time.Millisecond << attempt
}

// coreWritePaths are the POST routes that publish a score/project
// change through the core's publication path — every one of them must
// carry the four write fields and resend identically on a lost reply.
// Previews (dryrun intents, /api/files intent "check", take audition)
// and non-publication POSTs (transport, MIDI ports, draft previews,
// exports, layout saves, streaming take imports) stay on the plain
// call path.
var coreWritePaths = map[string]bool{
	"/api/intents": true, "/api/source": true, "/api/files": true,
	"/api/sound": true, "/api/undo": true, "/api/redo": true,
	"/api/toggle": true, "/api/record": true,
	"/api/instrument-build": true,
	"/api/instrument-fit":   true,
	"/api/song":             true, "/api/arrange": true, "/api/pattern": true,
	"/api/project": true, "/api/clip": true, "/api/automation": true,
	"/api/instrument": true, "/api/mixer": true,
	"/api/arrange/place-audio": true, "/api/automation/recording": true, "/api/takes": true,
	"/api/library/insert": true, "/api/library/save": true,
	"/api/sampler": true, "/api/plugins/freeze": true, "/api/plugins/unfreeze": true,
	"/api/create/starter": true, "/api/create/shape": true,
	"/api/create/progression": true, "/api/create/polish": true,
	"/api/create/prompt": true,
}

// isCoreWritePOST reports whether a POST to path with this payload is a
// publication write that must go through backend.write. Payload peeks
// keep previews out: a dryrun envelope, a files "check" and a take
// "audition" publish nothing.
func isCoreWritePOST(path string, input any) bool {
	isWrite := coreWritePaths[path] ||
		(strings.HasPrefix(path, "/api/history/") && strings.HasSuffix(path, "/revert")) ||
		(strings.HasPrefix(path, "/api/proposals/") && strings.HasSuffix(path, "/accept"))
	if !isWrite || input == nil {
		return false
	}
	data, err := json.Marshal(input)
	if err != nil {
		return false
	}
	var peek struct {
		DryRun bool   `json:"dryrun"`
		Write  bool   `json:"write"`
		Intent string `json:"intent"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(data, &peek); err != nil {
		return false
	}
	if path == "/api/sound" {
		return peek.Action == "morph" || peek.Action == "new_macro" || peek.Action == "keep"
	}
	if peek.DryRun && (path == "/api/intents" || strings.HasPrefix(path, "/api/create/")) {
		return false
	}
	if path == "/api/files" && (peek.Intent == "check" || peek.Action == "check") {
		return false
	}
	switch path {
	case "/api/takes":
		return peek.Action == "import" || peek.Action == "recover" || peek.Action == "comp" || peek.Action == "select"
	case "/api/automation/recording":
		return peek.Action == "keep"
	case "/api/instrument-build":
		return peek.Action != "remove"
	case "/api/plugins/freeze", "/api/plugins/unfreeze":
		return peek.Write
	}
	return true
}

func backendResponseLimit(path string) int64 {
	limit := int64(8 << 20)
	if path == "/api/workspace" || path == "/api/intents" || path == "/api/record" {
		limit = 32 << 20
	}
	// A detailed analysis can contain 131072 hit records and as many
	// peaks. The clip editor requests no per-placement split envelopes.
	if strings.HasPrefix(path, "/api/clip/transients?") {
		limit = 16 << 20
	}
	if strings.HasPrefix(path, "/api/visual-sampler/map?") {
		limit = recording.VisualMapRequestLimit
	}
	return limit
}

// write sends one logical core write: it attaches request_id, revision,
// source_revision and generation (from the captured context
// preconditions, else the payload itself — never a fresh workspace
// read), refuses before sending when a field is missing, and on a lost
// reply or an unknown outcome resends the identical body (same id)
// up to three times with backoff before reporting the outcome unknown.
func (b *backend) write(ctx context.Context, path string, input, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil || doc == nil {
		return fmt.Errorf("write to %s refused before sending: payload is not a JSON object", path)
	}
	field := func(name string) string {
		var v string
		if raw, ok := doc[name]; ok {
			_ = json.Unmarshal(raw, &v)
		}
		return v
	}
	pre, _ := writePreconditionsFrom(ctx)
	revision := pre.Revision
	if revision == "" {
		revision = field("revision")
	}
	sourceRevision := pre.SourceRevision
	if sourceRevision == "" {
		sourceRevision = field("source_revision")
	}
	if sourceRevision == "" {
		if receipt, ok := ctx.Value(expectedProjectSourcesKey{}).(string); ok {
			sourceRevision = receipt
		}
	}
	generation := pre.Generation
	if generation == "" {
		generation = field("generation")
	}
	requestID := pre.RequestID
	if requestID == "" {
		requestID = field("request_id")
	}
	if revision == "" {
		return fmt.Errorf("write to %s refused before sending: missing revision (the entry score revision the action read)", path)
	}
	if sourceRevision == "" {
		return fmt.Errorf("write to %s refused before sending: missing source_revision (the project revision the action read)", path)
	}
	if generation == "" {
		return fmt.Errorf("write to %s refused before sending: missing generation (the project generation the action read)", path)
	}
	if !edit.ValidGeneration(generation) {
		return fmt.Errorf("write to %s refused before sending: generation %q is not an unsigned decimal string", path, generation)
	}
	if requestID == "" {
		id, err := newWriteRequestID()
		if err != nil {
			return fmt.Errorf("write to %s refused before sending: mint request_id: %w", path, err)
		}
		requestID = id
	}
	if !edit.ValidRequestID(requestID) {
		return fmt.Errorf("write to %s refused before sending: request_id %q is not 32 lowercase hex characters", path, requestID)
	}
	setField := func(name, value string) {
		raw, _ := json.Marshal(value)
		doc[name] = raw
	}
	setField("request_id", requestID)
	setField("revision", revision)
	setField("source_revision", sourceRevision)
	setField("generation", generation)
	body, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < maxWriteAttempts; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(writeRetryBackoff(attempt - 1))
			select {
			case <-ctx.Done():
				timer.Stop()
				return &writeUnknownError{Path: path, RequestID: requestID, Err: ctx.Err()}
			case <-timer.C:
			}
		}
		response, err := b.requestBytes(ctx, http.MethodPost, path, body)
		if err != nil {
			lastErr = err
			continue
		}
		limit := backendResponseLimit(path)
		data, readErr := io.ReadAll(io.LimitReader(response.Body, limit+1))
		_ = response.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if int64(len(data)) > limit {
			return fmt.Errorf("audio service response exceeds %d MiB", limit>>20)
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			failure := &backendError{Status: response.StatusCode, Data: json.RawMessage(data)}
			var doc struct {
				Error   string `json:"error"`
				Outcome string `json:"outcome"`
				Code    string `json:"code"`
			}
			_ = json.Unmarshal(data, &doc)
			failure.Message = doc.Error
			if failure.Message == "" {
				failure.Message = strings.TrimSpace(string(data))
			}
			failure.Outcome, failure.Code = doc.Outcome, doc.Code
			if isUnknownWriteOutcome(failure) {
				lastErr = failure
				if attempt == maxWriteAttempts-1 {
					return &writeUnknownError{Path: path, RequestID: requestID, Err: failure}
				}
				continue
			}
			return failure
		}
		var ack struct {
			RequestID       string `json:"request_id"`
			Outcome         string `json:"outcome"`
			Revision        string `json:"revision"`
			RevisionAfter   string `json:"revision_after"`
			GenerationAfter string `json:"generation_after"`
		}
		if err := json.Unmarshal(data, &ack); err != nil || ack.RequestID != requestID || (ack.Outcome != "committed" && ack.Outcome != "unchanged") {
			lastErr = fmt.Errorf("core did not confirm request_id %s with a terminal success", requestID)
			continue
		}
		if receipt, ok := ctx.Value(workspaceWriteReceiptKey{}).(*workspaceWriteReceipt); ok {
			revisionAfter := ack.Revision
			if revisionAfter == "" {
				revisionAfter = ack.RevisionAfter
			}
			if revisionAfter != "" {
				receipt.Revision = revisionAfter
			}
			receipt.SourceRevision = response.Header.Get("X-Cicada-Write-Source-Revision")
			receipt.Outcome = ack.Outcome
			receipt.RequestID = requestID
			receipt.GenerationAfter = ack.GenerationAfter
		}
		if output == nil {
			return nil
		}
		return json.Unmarshal(data, output)
	}
	return &writeUnknownError{Path: path, RequestID: requestID, Err: lastErr}
}

// isUnknownWriteOutcome classifies a core error reply whose outcome is
// unknown (contract): publication_busy, recovered, read and write are
// resent identically; refusals and conflicts are returned at once.
func isUnknownWriteOutcome(failure *backendError) bool {
	if failure == nil {
		return false
	}
	if failure.Outcome == "unknown" {
		return true
	}
	switch failure.Code {
	case "publication_busy", "recovered", "read", "write":
		return true
	}
	return false
}

// writeReceipt reads the durable receipt for one request_id
// (GET /api/write-receipts/{id}). An absent receipt is outcome
// "unknown", never proof of anything — only a committed or unchanged
// receipt for that id settles an uncertain write.
type writeReceipt struct {
	Outcome         string `json:"outcome"`
	RequestID       string `json:"request_id"`
	Revision        string `json:"revision"`
	RevisionAfter   string `json:"revision_after"`
	GenerationAfter string `json:"generation_after"`
	Replayed        bool   `json:"replayed"`
}

func (b *backend) writeReceipt(ctx context.Context, requestID string) (writeReceipt, error) {
	var doc struct {
		writeReceipt
		Receipt *writeReceipt `json:"receipt"`
	}
	err := b.call(ctx, http.MethodGet, "/api/write-receipts/"+requestID, nil, &doc)
	if err != nil {
		var failure *backendError
		if errors.As(err, &failure) && failure.Status == http.StatusNotFound {
			return writeReceipt{Outcome: "unknown", RequestID: requestID}, nil
		}
		return writeReceipt{Outcome: "unknown", RequestID: requestID}, err
	}
	rec := doc.writeReceipt
	if rec.RequestID != requestID || (doc.Receipt != nil && (doc.Receipt.RequestID != requestID || doc.Receipt.Outcome != rec.Outcome)) {
		return writeReceipt{Outcome: "unknown", RequestID: requestID}, fmt.Errorf("write receipt does not match request_id %s", requestID)
	}
	if doc.Receipt != nil {
		rec = *doc.Receipt
	}
	if rec.Outcome == "" {
		rec.Outcome = "unknown"
	}
	return rec, nil
}

func (r writeReceipt) committed() bool {
	return r.Outcome == "committed" || r.Outcome == "unchanged"
}

func (r writeReceipt) acceptedRevision() string {
	if r.RevisionAfter != "" {
		return r.RevisionAfter
	}
	return r.Revision
}

func (b *backend) request(ctx context.Context, method, path string, input any) (*http.Response, error) {
	var data []byte
	if input != nil {
		var err error
		data, err = json.Marshal(input)
		if err != nil {
			return nil, err
		}
	}
	return b.requestBytes(ctx, method, path, data)
}

// requestBytes is the one place a request actually leaves: write()
// resends its exact bytes, so a retry is byte-identical by construction.
func (b *backend) requestBytes(ctx context.Context, method, path string, data []byte) (*http.Response, error) {
	var body io.Reader
	if data != nil {
		body = bytes.NewReader(data)
	}
	u := *b.url
	resource, err := url.ParseRequestURI(path)
	if err != nil || resource.IsAbs() || resource.Host != "" {
		return nil, fmt.Errorf("audio service resource must be a local path")
	}
	u.Path, u.RawPath, u.RawQuery = resource.Path, resource.RawPath, resource.RawQuery
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// A print travels with the small, retryable JSON placement receipt.
	// Keep the audio out of the JSON decoder and the write log.
	if method == http.MethodPost && path == "/api/arrange/place-audio" {
		if wav, ok := ctx.Value(songPrintKey{}).([]byte); ok {
			req.Header.Set("Content-Type", "audio/wav")
			req.Header.Set("X-Cicada-Placement", base64.RawStdEncoding.EncodeToString(data))
			req.Body = io.NopCloser(bytes.NewReader(wav))
			req.ContentLength = int64(len(wav))
			req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(wav)), nil }
		}
	}
	if receipt, ok := ctx.Value(expectedProjectSourcesKey{}).(string); ok && receipt != "" {
		req.Header.Set("X-Cicada-Source-Revision", receipt)
	}
	if inm, ok := ctx.Value(ifNoneMatchKey{}).(string); ok && inm != "" {
		req.Header.Set("If-None-Match", inm)
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	client := b.client
	if method == http.MethodGet && u.Path == "/api/clip/transients" {
		// Long recordings can take more than 15 seconds. The editor's
		// request context cancels the scan on navigation or reselection.
		copy := *client
		copy.Timeout = 0
		client = &copy
	}
	if method == http.MethodPost && (path == "/api/record" || path == "/api/intents") {
		copy := *client
		copy.Timeout = 30 * time.Second // large retained gesture takes compile before acknowledgment
		if path == "/api/intents" && ctx.Value(renderCompareTimeoutKey{}) == true {
			copy.Timeout = 120 * time.Second // compare both full renders before publishing the edit
		}
		client = &copy
	}
	if method == http.MethodPost && (path == "/api/source" || path == "/api/instrument-build" || path == "/api/production/preview") {
		copy := *client
		copy.Timeout = 120 * time.Second // a capture-review accept commit must not die at the 15 s default while the core holds its commit lock
		client = &copy
	}
	if method == http.MethodPost && (path == "/api/arrange" || path == "/api/create/polish" || path == "/api/arrange/place-audio") {
		copy := *client
		copy.Timeout = 60 * time.Second // a placement variation or mix polish checks rendered sound
		client = &copy
	}
	if method == http.MethodPost && path == "/api/instrument-draft/soundpack" {
		copy := *client
		copy.Timeout = 3*time.Minute + 5*time.Second
		client = &copy
	}
	var patternPeek struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(data, &patternPeek)
	if method == http.MethodPost && path == "/api/pattern" && patternPeek.Action == "duplicate" {
		copy := *client
		copy.Timeout = 60 * time.Second // material copies check the original song's sound
		client = &copy
	}
	if method == http.MethodPost && resource.Path == "/api/midi/input" {
		copy := *client
		copy.Timeout = 0 // The mounted Live panel owns this input stream.
		client = &copy
	}
	if strings.HasPrefix(resource.Path, "/api/sampler") || method == http.MethodPost && resource.Path == "/api/audio/config" {
		copy := *client
		copy.Timeout = 60 * time.Second
		if resource.Path == "/api/audio/config" {
			// Wait for the user's native permission response. The browser
			// request context still cancels if its caller leaves.
			copy.Timeout = 0
		}
		client = &copy
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Tymbal service is unavailable: %w", err)
	}
	return response, nil
}

// postStream sends one streaming JSON body to the backend without assembling
// it in memory. The publish route uses it for sealed capture imports, whose
// base64 PCM body can dwarf the 4 KiB forwarding helper's inputs. The child
// bearer and the source-revision receipt travel as headers, redirects are
// never followed (the shared client already refuses them), and the exchange
// is time-bounded so a stalled import cannot hold the workspace open.
func (b *backend) postStream(ctx context.Context, path, sourceRevision string, body io.Reader) (*http.Response, error) {
	u := *b.url
	resource, err := url.ParseRequestURI(path)
	if err != nil || resource.IsAbs() || resource.Host != "" {
		return nil, fmt.Errorf("audio service resource must be a local path")
	}
	u.Path, u.RawPath, u.RawQuery = resource.Path, resource.RawPath, resource.RawQuery
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if sourceRevision != "" {
		req.Header.Set("X-Cicada-Source-Revision", sourceRevision)
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	copy := *b.client
	copy.Timeout = 2 * time.Minute // writing a full sealed take can take longer than a small command
	client := &copy
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Tymbal service is unavailable: %w", err)
	}
	return response, nil
}

func (b *backend) callWorkspace(ctx context.Context, out *workspace) error {
	b.wsMu.Lock()
	etag := b.wsETag
	cached := b.wsCached
	b.wsMu.Unlock()
	reqCtx := ctx
	if etag != "" {
		reqCtx = context.WithValue(ctx, ifNoneMatchKey{}, etag)
	}
	response, err := b.request(reqCtx, http.MethodGet, "/api/workspace", nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	limit := backendResponseLimit("/api/workspace")
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("audio service response exceeds %d MiB", limit>>20)
	}
	if response.StatusCode == http.StatusNotModified {
		if etag == "" {
			return &backendError{Status: response.StatusCode, Message: strings.TrimSpace(string(data)), Data: json.RawMessage(data)}
		}
		*out = cached
		out.File = ""
		out.FileRevision = ""
		out.DiskSource = ""
		out.DiskRevision = ""
		out.HasDraft = false
		out.SourceDraft = draft{}
		out.SourceCopies = nil
		out.RecoveryError = ""
		out.Edition = 0
		out.mixer = nil
		if out.Generation == "" {
			out.Generation = "0"
		}
		return nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failure struct {
			Error   string `json:"error"`
			Outcome string `json:"outcome"`
			Code    string `json:"code"`
		}
		_ = json.Unmarshal(data, &failure)
		if failure.Error == "" {
			failure.Error = strings.TrimSpace(string(data))
		}
		return &backendError{Status: response.StatusCode, Message: failure.Error, Data: json.RawMessage(data), Outcome: failure.Outcome, Code: failure.Code}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return err
	}
	if out.Generation == "" {
		out.Generation = "0"
	}
	out.clipSources = &clipSourceCache{}
	if respETag := response.Header.Get("ETag"); respETag != "" {
		b.wsMu.Lock()
		b.wsETag = respETag
		b.wsCached = *out
		b.wsMu.Unlock()
	} else {
		b.wsMu.Lock()
		b.wsETag = ""
		b.wsCached = workspace{}
		b.wsMu.Unlock()
	}
	return nil
}

func (b *backend) call(ctx context.Context, method, path string, input, output any) error {
	if method == http.MethodPost && isCoreWritePOST(path, input) {
		return b.write(ctx, path, input, output)
	}
	if method == http.MethodGet && path == "/api/workspace" {
		if out, ok := output.(*workspace); ok {
			return b.callWorkspace(ctx, out)
		}
	}
	response, err := b.request(ctx, method, path, input)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	limit := backendResponseLimit(path)
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return fmt.Errorf("audio service response exceeds %d MiB", limit>>20)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failure struct {
			Error   string `json:"error"`
			Outcome string `json:"outcome"`
			Code    string `json:"code"`
		}
		_ = json.Unmarshal(data, &failure)
		if failure.Error == "" {
			failure.Error = strings.TrimSpace(string(data))
		}
		return &backendError{Status: response.StatusCode, Message: failure.Error, Data: json.RawMessage(data), Outcome: failure.Outcome, Code: failure.Code}
	}
	if method == http.MethodPost {
		if receipt, ok := ctx.Value(workspaceWriteReceiptKey{}).(*workspaceWriteReceipt); ok {
			var acknowledgment workspaceWriteReceipt
			if json.Unmarshal(data, &acknowledgment) == nil {
				if acknowledgment.Revision != "" {
					receipt.Revision = acknowledgment.Revision
				}
				receipt.SourceRevision = response.Header.Get("X-Cicada-Write-Source-Revision")
				receipt.Outcome = acknowledgment.Outcome
				receipt.RequestID = acknowledgment.RequestID
				receipt.GenerationAfter = acknowledgment.GenerationAfter
			}
		}
	}
	if output == nil {
		return nil
	}
	if err := json.Unmarshal(data, output); err != nil {
		return err
	}
	if ws, ok := output.(*workspace); ok && ws.Generation == "" {
		// A workspace read that reports no generation is at
		// generation "0"; normalize once, at capture time.
		ws.Generation = "0"
	}
	return nil
}

type projectFile struct {
	Name        string                `json:"name"`
	Source      string                `json:"source"`
	Revision    string                `json:"revision"`
	Diagnostics []notation.Diagnostic `json:"diagnostics"`
}

type workspace struct {
	Files             []projectFile       `json:"files"`
	File              string              `json:"-"`
	FileRevision      string              `json:"-"`
	ProjectRevision   string              `json:"projectRevision"`
	DiskSource        string              `json:"-"`
	DiskRevision      string              `json:"-"`
	HasDraft          bool                `json:"-"`
	SourceDraft       draft               `json:"-"`
	SourceCopies      []savedSource       `json:"-"`
	RecoveryError     string              `json:"-"`
	Edition           int                 `json:"-"`
	Source            string              `json:"source"`
	Revision          string              `json:"revision"`
	SourceRevision    string              `json:"source_revision"`
	Generation        string              `json:"generation"`
	Filename          string              `json:"filename"`
	Valid             bool                `json:"valid"`
	Error             string              `json:"error"`
	Project           *project.Project    `json:"project"`
	PackArticulations map[string][]string `json:"packArticulations,omitempty"`
	// mixer reads /api/mixer at most once per request. loadWorkspace sets it;
	// copies of the workspace made later share the same read.
	mixer func() (mixerState, error)
	// Only saved files from this workspace share source ranges. A new
	// workspace response replaces the cache, a 304 reuses it.
	clipSources *clipSourceCache
}

type transport struct {
	Playing   bool   `json:"playing"`
	Bar       int64  `json:"bar"`
	Step      int64  `json:"step"`
	Backend   string `json:"activeBackend"`
	Error     string `json:"error"`
	Listening string `json:"listeningStatus"`
}

type audioOptions struct {
	InputDevice       string           `json:"inputDevice"`
	OutputDevice      string           `json:"outputDevice"`
	InputEnabled      bool             `json:"inputEnabled"`
	MonitorMuted      bool             `json:"monitorMuted"`
	MonitorGain       float64          `json:"monitorGain"`
	MonitorMode       string           `json:"monitorMode"`
	VocoderEnabled    bool             `json:"vocoderEnabled,omitempty"`
	Vocoder           vocoder.Settings `json:"vocoder,omitzero"`
	AmpEnabled        bool             `json:"ampEnabled"`
	AmpDrive          float64          `json:"ampDrive"`
	AmpTone           float64          `json:"ampTone"`
	AmpOutput         float64          `json:"ampOutput"`
	AmpCabinet        int              `json:"ampCabinet"`
	RecordingOffsetMS float64          `json:"recordingOffsetMS"`
	PeriodFrames      int              `json:"periodFrames"`
}
type audioDevice struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Inputs            int    `json:"inputs"`
	Outputs           int    `json:"outputs"`
	DefaultInput      bool   `json:"defaultInput"`
	DefaultOutput     bool   `json:"defaultOutput"`
	MinPeriod         int    `json:"minPeriod"`
	MaxPeriod         int    `json:"maxPeriod"`
	DefaultPeriod     int    `json:"defaultPeriod"`
	FundamentalPeriod int    `json:"fundamentalPeriod"`
}
type audioState struct {
	SettingsWarning string `json:"settingsWarning"`
	Inventory       struct {
		Supported        bool          `json:"supported"`
		CaptureSupported *bool         `json:"captureSupported"`
		InputAccess      string        `json:"inputAccess"`
		InputMessage     string        `json:"inputMessage"`
		Backend          string        `json:"backend"`
		BackendName      string        `json:"backendName"`
		Host             string        `json:"host"`
		Message          string        `json:"message"`
		Devices          []audioDevice `json:"devices"`
		BufferChoices    []int         `json:"bufferChoices"`
	} `json:"inventory"`
	Options audioOptions         `json:"options"`
	Runtime control.AudioRuntime `json:"runtime"`
	Playing bool                 `json:"playing"`
	Status  string               `json:"status"`
}

type mixerField struct {
	Path        string               `json:"path"`
	Value       any                  `json:"value"`
	SourceValue string               `json:"sourceValue"`
	Choices     []string             `json:"choices"`
	Supported   bool                 `json:"supported"`
	Reason      string               `json:"reason"`
	Descriptor  paramdefs.Descriptor `json:"descriptor"`
}
type mixerSend struct {
	mixerField
	To string `json:"to"`
	// Level is the send level as the score writes it, such as "-12dB" or
	// "0.25"; Value is the linear gain the engine uses. Pre is a pre-fader tap.
	Level string `json:"level"`
	Pre   bool   `json:"pre"`
}
type mixerStrip struct {
	Name string `json:"name"`
	ID   string `json:"id"`
	// SourceKind is a track's instrument kind; buses and the master have none.
	SourceKind string                `json:"sourceKind"`
	Fields     map[string]mixerField `json:"fields"`
	Sends      []mixerSend           `json:"sends"`
	Inserts    []string              `json:"inserts"`
}
type mixerReturn struct {
	Name string `json:"name"`
	// Kind is the effect kind, such as "delay", "reverb" or "eq".
	Kind   string       `json:"kind"`
	Meter  string       `json:"meter"`
	Fields []mixerField `json:"fields"`
}
type mixerState struct {
	Edition  int           `json:"edition"`
	Revision string        `json:"revision"`
	Tracks   []mixerStrip  `json:"tracks"`
	Buses    []mixerStrip  `json:"buses"`
	Master   mixerStrip    `json:"master"`
	Returns  []mixerReturn `json:"returns"`
	Effects  []mixerReturn `json:"effects"`
}
