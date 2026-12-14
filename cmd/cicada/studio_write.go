package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/edit/editlog"
)

// studioWrite routes admit through the shared write path (the CIC-24c3
// contract): the four preconditions are required, a completed
// request_id replays its stored receipt before any revision, cursor or
// draft check, a conflicting one refuses, revisions and generation are
// checked, and a successful write stores a terminal receipt and
// advances the generation once. Previews (dryRun) and reads take none
// of the four fields and are never admitted.
func (s *studio) admitStudioWrite(operation string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.path == "" {
			next(w, r)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			parsed, err := url.Parse(origin)
			if err != nil || parsed.Host != r.Host || parsed.Scheme != "http" {
				studioWriteRefusal(w, http.StatusForbidden, "usage", "cross-origin edits are not allowed")
				return
			}
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			if operation == "intents" {
				s.passThroughCoded(w, r, next)
			} else {
				studioWriteRefusal(w, http.StatusBadRequest, "decode", "expected application/json")
			}
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 160<<20))
		if err != nil {
			studioWriteRefusal(w, http.StatusBadRequest, "decode", err.Error())
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		fields := map[string]json.RawMessage{}
		isObject := json.Unmarshal(body, &fields) == nil && fields != nil
		stringField := func(name string) string {
			if raw, ok := fields[name]; ok {
				var v string
				if json.Unmarshal(raw, &v) == nil {
					return v
				}
			}
			return ""
		}
		if !isObject {
			if operation == "intents" {
				s.passThroughCoded(w, r, next)
			} else {
				studioWriteRefusal(w, http.StatusBadRequest, "decode", "expected one JSON object")
			}
			return
		}
		// Only routes that actually decode a preview flag may skip admission.
		// Decode the same typed flags as the handler, including JSON case folding.
		var mode struct {
			DryRun      bool   `json:"dryrun"`
			DryRunSnake bool   `json:"dry_run"`
			Action      string `json:"action"`
			Write       bool   `json:"write"`
		}
		if err := json.Unmarshal(body, &mode); err != nil {
			studioWriteRefusal(w, http.StatusBadRequest, "decode", err.Error())
			return
		}
		if studioWriteBypass(operation, mode.Action, mode.DryRun || mode.DryRunSnake, mode.Write) {
			next(w, r)
			return
		}
		pre := requestPreconditions{
			RequestID:      stringField("request_id"),
			Revision:       stringField("revision"),
			SourceRevision: stringField("source_revision"),
			Generation:     stringField("generation"),
		}
		if operation == "intents" && pre.SourceRevision == "" {
			// Studio's long-standing header receipt for intents batches.
			pre.SourceRevision = r.Header.Get("X-Cicada-Source-Revision")
		}
		if field := missingPrecondition(pre); field != "" {
			studioWriteRefusal(w, http.StatusBadRequest, "usage", missingPreconditionError(field).Error())
			return
		}
		payload := cloneRawFields(fields)
		for _, k := range []string{"request_id", "revision", "source_revision", "generation"} {
			delete(payload, k)
		}
		if operation == "proposal-accept" || operation == "revert" {
			// A path parameter identifies the proposal or history entry.
			fieldsJSON, _ := json.Marshal(payload)
			idJSON, _ := json.Marshal(r.PathValue("id"))
			payload = map[string]json.RawMessage{"id": idJSON, "body": fieldsJSON}
		}
		payloadBytes, _ := json.Marshal(payload)
		hashInput := edits.RequestHashInput{
			Operation: operation, Target: projectTarget(s.path),
			Revision: pre.Revision, SourceRevision: pre.SourceRevision, Generation: pre.Generation,
			Payload: payloadBytes,
		}
		if operation == "instrument-build" {
			hashInput.Scene = stringField("scene")
			if raw, ok := fields["hits"]; ok {
				_ = json.Unmarshal(raw, &hashInput.KeptHits)
			}
		}
		hash, herr := edits.RequestHash(hashInput)
		if herr != nil {
			studioWriteRefusal(w, http.StatusBadRequest, "usage", herr.Error())
			return
		}
		// Keep the publication lock through staging, exchange and receipt.
		adm, code, aerr := admitWriteRequest(s.path, pre, hash)
		generation := adm.generation
		replayed := adm.replayDoc != nil
		recovered := adm.recovered != nil
		defer adm.close()
		if replayed {
			s.studioReplayReceipt(w, r, adm, pre, hash, generation)
			return
		}
		if recovered {
			rec := adm.recovered
			body := map[string]any{
				"error": aerr.Error(), "code": "recovered", "outcome": "unknown",
			}
			if rec != nil {
				body["operation_id"] = rec.OperationID
				body["recovered"] = map[string]any{
					"operation_id": rec.OperationID, "outcome": rec.Outcome,
					"files_changed": rec.FilesChanged,
				}
			}
			studioJSON(w, http.StatusConflict, body)
			return
		}
		if aerr != nil {
			var amb *editlog.AmbiguousRecoveryError
			if errors.As(aerr, &amb) {
				body := map[string]any{
					"error": "pending publication could not be recovered: " + aerr.Error(),
					"code":  "recovery_conflict", "outcome": "conflict", "written": adm.reconcile.FilesChanged,
				}
				operationID := amb.OperationID
				if tx, found, lerr := editlog.LoadPendingTransaction(s.path); lerr == nil && found {
					operationID = tx.ID
					body["recovery_pending"] = true
				}
				if operationID != "" {
					body["operation_id"] = operationID
				}
				if adm.reconcile.FilesChanged {
					body["files_changed"] = true
				}
				studioJSON(w, http.StatusConflict, body)
				return
			}
			if code == "" {
				code = "write"
			}
			status := http.StatusInternalServerError
			if code == "publication_busy" || code == "request_id_conflict" || code == "recovery_conflict" {
				status = http.StatusConflict
			}
			studioWriteRefusal(w, status, code, aerr.Error())
			return
		}
		// Revision, source and generation checks (after the replay
		// lookup, so a resend wins over every one of them).
		current, err := os.ReadFile(s.path)
		if err != nil {
			studioWriteRefusal(w, http.StatusInternalServerError, "read", err.Error())
			return
		}
		targetBytes := current
		if operation == "files" {
			if name := stringField("file"); name != "" {
				p, ferr := s.filePath(name)
				if ferr != nil {
					s.passThroughCoded(w, r, next)
					return
				}
				if p != s.path {
					if b, rerr := os.ReadFile(p); rerr == nil {
						targetBytes = b
					}
				}
			}
		}
		if operation != "plugin-freeze" && operation != "plugin-unfreeze" && operation != "takes" && pre.Revision != studioRevision(targetBytes) {
			studioJSON(w, http.StatusConflict, map[string]any{
				"error":           "score changed on disk; reload before saving",
				"code":            "revision_mismatch",
				"outcome":         "refused",
				"revision":        studioRevision(current),
				"source":          string(current),
				"playingRevision": s.playingRevision(),
			})
			return
		}
		captured, cerr := capturedScoreRevision(s.path, current)
		if cerr != nil {
			studioWriteRefusal(w, http.StatusUnprocessableEntity, "source_unavailable",
				"this project cannot supply a source revision; repair the project, then preview again: "+cerr.Error())
			return
		}
		if !(operation == "takes" && mode.Action == "import") && pre.SourceRevision != captured {
			studioJSON(w, http.StatusConflict, map[string]any{
				"error":           sourceMismatchMessage(operation),
				"code":            "revision_mismatch",
				"outcome":         "refused",
				"revision":        studioRevision(current),
				"source":          string(current),
				"playingRevision": s.playingRevision(),
			})
			return
		}
		if !(operation == "takes" && mode.Action == "import") && generation != "" && pre.Generation != generation {
			studioWriteRefusal(w, http.StatusConflict, "revision_mismatch",
				fmt.Sprintf("project generation is %s, write targets generation %s", generation, pre.Generation))
			return
		}
		rec := &studioCaptureWriter{header: http.Header{}, admission: adm}
		next(rec, r)
		s.finishStudioWrite(w, operation, pre, hash, rec)
	}
}

func sourceMismatchMessage(operation string) string {
	return "saved score files or libraries changed; refresh Studio before editing. Refresh Studio before saving this edit."
}

// passThroughCoded runs a handler the wrapper does not admit (wrong
// content type, or a body that is not one JSON object) and codes its
// refusal reply without admitting a receipt.
func (s *studio) passThroughCoded(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	rec := &studioCaptureWriter{header: http.Header{}}
	next(rec, r)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	if status >= 400 {
		doc := map[string]any{}
		if json.Unmarshal(bytes.TrimSpace(rec.body.Bytes()), &doc) == nil && doc != nil {
			if _, ok := doc["code"]; !ok {
				code := studioCodeForStatus(status)
				doc["code"] = code
				doc["outcome"] = outcomeForCode(code)
			}
			rec.body.Reset()
			data, _ := json.Marshal(doc)
			rec.body.Write(data)
		}
	}
	rec.flush(w)
}

// studioWriteBypass reports the per-operation previews that stay
// keyless: a files check, an instrument-build hit removal (an
// in-memory preview pack), and take actions that only arm, audition
// or listen.
func studioWriteBypass(operation, action string, dryRun, write bool) bool {
	switch operation {
	case "intents", "create-starter", "create-shape", "create-progression", "create-polish", "create-prompt":
		return dryRun
	case "files":
		return action == "check"
	case "instrument-build":
		return action == "remove"
	case "plugin-freeze", "plugin-unfreeze":
		return !write
	case "automation-recording":
		return action != "keep"
	case "takes":
		switch action {
		case "select", "comp", "recover", "import":
			return false
		}
		return true
	}
	return false
}

func cloneRawFields(in map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// studioWriteRefusal writes a coded refusal: every refusal on an
// admitted route carries a top-level code and its contract outcome.
func studioWriteRefusal(w http.ResponseWriter, status int, code, message string) {
	outcome := outcomeForCode(code)
	if outcome == "" {
		outcome = "refused"
	}
	studioJSON(w, status, map[string]any{
		"error": message, "code": code, "outcome": outcome,
	})
}

func studioCodeForStatus(status int) string {
	switch {
	case status == http.StatusBadRequest:
		return "decode"
	case status == http.StatusNotFound || status == http.StatusUnprocessableEntity:
		return "intent_refused"
	case status == http.StatusConflict:
		return "revision_mismatch"
	default:
		return "write"
	}
}

func studioAdmission(w http.ResponseWriter) *writeAdmission {
	if wrapped, ok := w.(*studioRecordingResponse); ok {
		return studioAdmission(wrapped.ResponseWriter)
	}
	if rec, ok := w.(*studioCaptureWriter); ok {
		return rec.admission
	}
	return nil
}

type studioCaptureWriter struct {
	admission *writeAdmission
	header    http.Header
	body      bytes.Buffer
	status    int
}

func (c *studioCaptureWriter) Header() http.Header { return c.header }
func (c *studioCaptureWriter) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
}
func (c *studioCaptureWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.body.Write(p)
}
func (c *studioCaptureWriter) flush(w http.ResponseWriter) {
	for k, vs := range c.header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	status := c.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(c.body.Bytes())
}

// studioReplayReceipt answers a resend from the stored terminal
// receipt: replayed, never written, with the current generation.
func (s *studio) studioReplayReceipt(w http.ResponseWriter, r *http.Request, adm *writeAdmission, pre requestPreconditions, hash, generation string) {
	rawReceipt := adm.replayRaw
	receiptOutcome := adm.replayOutcome
	if len(rawReceipt) == 0 {
		lookup, err := editlog.LookupRequest(s.path, pre.RequestID, hash)
		if err != nil || lookup.Kind != editlog.RequestReplay {
			studioWriteRefusal(w, http.StatusConflict, "recovery_conflict", "stored receipt cannot be read")
			return
		}
		rawReceipt = lookup.Receipt.Receipt
		receiptOutcome = lookup.Receipt.Outcome
	}
	doc := map[string]any{}
	if err := json.Unmarshal(rawReceipt, &doc); err != nil {
		studioWriteRefusal(w, http.StatusConflict, "recovery_conflict", "stored receipt cannot be read")
		return
	}
	if rev, ok := doc["source_revision_after"].(string); ok && rev != "" {
		w.Header().Set("X-Cicada-Write-Source-Revision", rev)
	}
	doc["replayed"] = true
	doc["written"] = false
	doc["current_generation"] = generation
	if _, ok := doc["outcome"]; !ok {
		doc["outcome"] = receiptOutcome
	}
	if _, ok := doc["request_id"]; !ok {
		doc["request_id"] = pre.RequestID
	}
	if _, ok := doc["request_hash"]; !ok {
		doc["request_hash"] = hash
	}
	studioJSON(w, http.StatusOK, doc)
}

// finishStudioWrite stores the terminal receipt (and advances the
// generation once for a committed write) after a successful handler,
// then flushes the enriched reply. A refusal reply is flushed with a
// code added when the handler did not set one.
func (s *studio) finishStudioWrite(w http.ResponseWriter, operation string, pre requestPreconditions, hash string, rec *studioCaptureWriter) {
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	body := bytes.TrimSpace(rec.body.Bytes())
	doc := map[string]any{}
	isObject := json.Unmarshal(body, &doc) == nil && doc != nil
	if status >= 400 {
		if isObject {
			if _, ok := doc["code"]; !ok {
				code := studioCodeForStatus(status)
				doc["code"] = code
				doc["outcome"] = outcomeForCode(code)
			} else if existing, _ := doc["outcome"].(string); existing == "" {
				outcome := ""
				if code, _ := doc["code"].(string); code != "" {
					outcome = outcomeForCode(code)
				}
				if outcome == "" {
					if status >= 500 {
						outcome = "unknown"
					} else {
						outcome = "refused"
					}
				}
				doc["outcome"] = outcome
			}
			rec.body.Reset()
			data, _ := json.Marshal(doc)
			rec.body.Write(data)
		}
		rec.flush(w)
		return
	}
	// A dry-run or preview 200 stays keyless: no receipt, no advance.
	if isObject {
		if dry, _ := doc["dryRun"].(bool); dry {
			rec.flush(w)
			return
		}
		if dry, _ := doc["dry_run"].(bool); dry {
			rec.flush(w)
			return
		}
	}
	outcome := editlog.RequestOutcomeCommitted
	generationAfter := pre.Generation
	if isObject {
		if unchanged, _ := doc["unchanged"].(bool); unchanged {
			outcome = editlog.RequestOutcomeUnchanged
		} else if alreadyBalanced, _ := doc["alreadyBalanced"].(bool); alreadyBalanced {
			outcome = editlog.RequestOutcomeUnchanged
		} else if written, hasWritten := doc["written"].(bool); hasWritten && !written {
			outcome = editlog.RequestOutcomeUnchanged
		}
	}
	if operation == "takes" {
		// The take route keeps its legacy projection body (no unchanged
		// flag): an unchanged selection is one whose entry bytes did
		// not move.
		if b, err := os.ReadFile(s.path); err == nil && studioRevision(b) == pre.Revision {
			outcome = editlog.RequestOutcomeUnchanged
		}
	}
	if outcome == editlog.RequestOutcomeCommitted {
		after, err := editlog.IncrementGeneration(pre.Generation)
		if err != nil {
			studioWriteRefusal(w, http.StatusBadRequest, "usage", err.Error())
			return
		}
		generationAfter = after
	}
	receiptDoc := doc
	if !isObject {
		receiptDoc = map[string]any{"response": string(body)}
	}
	receiptDoc["request_id"] = pre.RequestID
	receiptDoc["request_hash"] = hash
	receiptDoc["outcome"] = outcome
	receiptDoc["generation"] = pre.Generation
	receiptDoc["generation_after"] = generationAfter
	if _, ok := receiptDoc["revision_before"]; !ok {
		receiptDoc["revision_before"] = pre.Revision
	}
	receiptDoc["written"] = outcome == editlog.RequestOutcomeCommitted
	receiptBytes, _ := json.Marshal(receiptDoc)
	if rec.admission.studioTx != nil {
		tx := rec.admission.studioTx
		receiptDoc["outcome"] = tx.Outcome
		receiptDoc["generation_after"] = tx.GenerationAfter
		receiptDoc["written"] = tx.Outcome == editlog.RequestOutcomeCommitted
		receiptBytes, _ = json.Marshal(receiptDoc)
	} else if err := s.persistStudioReceipt(pre, hash, outcome, generationAfter, receiptBytes); err != nil {
		studioWriteRefusal(w, http.StatusInternalServerError, "write", err.Error())
		return
	}
	rec.body.Reset()
	rec.body.Write(receiptBytes)
	rec.flush(w)
}

func (s *studio) persistStudioReceipt(pre requestPreconditions, hash, outcome, generationAfter string, receipt []byte) error {
	if err := editlog.WriteRequestReceipt(s.path, editlog.RequestReceipt{
		RequestID: pre.RequestID, RequestHash: hash, Outcome: outcome, Receipt: receipt,
	}); err != nil {
		return err
	}
	if outcome == editlog.RequestOutcomeCommitted {
		return editlog.AdvanceGeneration(s.path, pre.Generation, generationAfter)
	}
	return nil
}

// writeReceipt reports one request's durable state: committed or
// unchanged from its terminal receipt, pending from a still-open
// publication transaction, or unknown when neither exists.
func (s *studio) writeReceipt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("request_id")
	unknown := func() {
		studioJSON(w, http.StatusNotFound, map[string]any{
			"request_id": id, "state": "unknown", "code": "unknown_request",
		})
	}
	if !edits.ValidRequestID(id) {
		unknown()
		return
	}
	data, err := os.ReadFile(editlog.RequestPath(s.path, id))
	if err == nil {
		var rec editlog.RequestReceipt
		if json.Unmarshal(data, &rec) != nil || rec.RequestID != id || (rec.Outcome != "committed" && rec.Outcome != "unchanged") {
			studioWriteRefusal(w, http.StatusConflict, "recovery_conflict", "invalid stored receipt")
			return
		}
		var doc map[string]any
		if json.Unmarshal(rec.Receipt, &doc) != nil || doc["request_id"] != id || doc["outcome"] != rec.Outcome {
			studioWriteRefusal(w, http.StatusConflict, "recovery_conflict", "invalid stored receipt")
			return
		}
		studioJSON(w, http.StatusOK, map[string]any{
			"id": id, "request_id": id, "request_hash": rec.RequestHash,
			"state": rec.Outcome, "status": rec.Outcome, "outcome": rec.Outcome, "receipt": doc,
		})
		return
	}
	if !errors.Is(err, os.ErrNotExist) {
		studioWriteRefusal(w, http.StatusInternalServerError, "read", err.Error())
		return
	}
	tx, found, terr := editlog.LoadPendingTransaction(s.path)
	if terr != nil {
		studioWriteRefusal(w, http.StatusConflict, "recovery_conflict", terr.Error())
		return
	}
	if found && tx.RequestID == id {
		studioJSON(w, http.StatusOK, map[string]any{
			"request_id": id, "request_hash": tx.RequestHash, "state": "pending",
			"operation_id": tx.ID, "generation_before": tx.GenerationBefore,
			"generation_after": tx.GenerationAfter,
		})
		return
	}
	pubState, pubFound, pubErr := editlog.LoadPublication(s.path)
	if pubErr != nil {
		studioWriteRefusal(w, http.StatusConflict, "recovery_conflict", pubErr.Error())
		return
	}
	if pubFound && pubState.Pending != nil && pubState.Pending.RequestID == id {
		pendingPath := s.path
		if pubState.Pending.EntryScore != "" {
			pendingPath = pubState.Pending.EntryScore
		}
		if subTx, subFound, subErr := editlog.LoadPendingTransaction(pendingPath); subErr != nil {
			studioWriteRefusal(w, http.StatusConflict, "recovery_conflict", subErr.Error())
			return
		} else if subFound && subTx.RequestID == id {
			studioJSON(w, http.StatusOK, map[string]any{
				"request_id": id, "request_hash": subTx.RequestHash, "state": "pending",
				"operation_id": subTx.ID, "generation_before": subTx.GenerationBefore,
				"generation_after": subTx.GenerationAfter,
			})
			return
		}
		studioJSON(w, http.StatusOK, map[string]any{
			"request_id": id, "state": "pending", "operation_id": pubState.Pending.OperationID,
		})
		return
	}
	unknown()
}
