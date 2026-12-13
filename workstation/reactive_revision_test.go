package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"m31labs.dev/gosx/action"
)

func TestReactiveWriteReceiptDetectsInterveningSave(t *testing.T) {
	for _, ignoreResponse := range []bool{false, true} {
		t.Run(fmt.Sprintf("ignored-response=%v", ignoreResponse), func(t *testing.T) {
			readStarted, saved := make(chan struct{}), make(chan struct{})
			audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/pattern":
					var req map[string]any
					_ = json.NewDecoder(r.Body).Decode(&req)
					_ = json.NewEncoder(w).Encode(map[string]any{"revision": "own-save", "valid": true, "request_id": req["request_id"], "outcome": "committed"})
				case "/api/workspace":
					close(readStarted)
					select {
					case <-saved:
					case <-r.Context().Done():
						return
					}
					_ = json.NewEncoder(w).Encode(workspace{Revision: "intervening-save", Filename: "test.cicada", Source: "title \"Other edit\"\n", Valid: true})
				default:
					_, _ = io.WriteString(w, `{}`)
				}
			}))
			defer audio.Close()
			b, err := newBackend(audio.URL)
			if err != nil {
				t.Fatal(err)
			}
			s := &studioApp{backend: b}
			handler := s.mutation("/api/pattern", func(fields map[string]string) (any, error) { return fields, nil })
			if ignoreResponse {
				handler = func(ctx *action.Context) error {
					if err := b.call(ctx.Request.Context(), http.MethodPost, "/api/pattern", ctx.FormData, nil); err != nil {
						return err
					}
					ctx.Redirect("/?panel=patterns")
					return nil
				}
			}
			request := httptest.NewRequest(http.MethodPost, "/__actions/pattern", strings.NewReader(`{"revision":"initial","generation":"0","source_revision":"displayed-sources","__cicada_location":"/?panel=patterns"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json")
			request.Header.Set("X-Cicada-Reactive", "1")
			response := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				s.serveAction(response, request, "pattern", handler)
				close(done)
			}()
			// Another editor saves after the acknowledgment but before the read.
			select {
			case <-readStarted:
			case <-time.After(5 * time.Second):
				close(saved)
				t.Fatal("the projection read did not start")
			}
			close(saved)
			<-done
			var result action.Result
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			var receipt struct {
				Revision        string `json:"revision"`
				WriteRevision   string `json:"writeRevision"`
				Saved           bool   `json:"saved"`
				RefreshRequired bool   `json:"refreshRequired"`
			}
			if err := json.Unmarshal(result.Data, &receipt); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK || !result.OK || receipt.Revision != "intervening-save" || receipt.WriteRevision != "own-save" || !receipt.Saved || !receipt.RefreshRequired {
				t.Fatalf("intervening save was accepted as our acknowledgment: status=%d ok=%v receipt=%+v", response.Code, result.OK, receipt)
			}
		})
	}
}

func TestReactiveSourceReceiptDetectsEntryIdenticalOutsideSave(t *testing.T) {
	for _, outside := range []bool{false, true} {
		t.Run(fmt.Sprintf("outside=%v", outside), func(t *testing.T) {
			readSources := "own-sources"
			if outside {
				readSources = "outside-sources"
			}
			audio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/pattern":
					w.Header().Set("X-Cicada-Write-Source-Revision", "own-sources")
					var req map[string]any
					_ = json.NewDecoder(r.Body).Decode(&req)
					_ = json.NewEncoder(w).Encode(map[string]any{"revision": "same-entry", "valid": true, "request_id": req["request_id"], "outcome": "committed"})
				case "/api/workspace":
					json.NewEncoder(w).Encode(workspace{Revision: "same-entry", SourceRevision: readSources, Filename: "main.cicada", Source: "title \"Saved project\"\n", Valid: true})
				default:
					io.WriteString(w, `{}`)
				}
			}))
			defer audio.Close()
			backend, err := newBackend(audio.URL)
			if err != nil {
				t.Fatal(err)
			}
			s := &studioApp{backend: backend}
			handler := s.mutation("/api/pattern", func(fields map[string]string) (any, error) { return fields, nil })
			request := httptest.NewRequest(http.MethodPost, "/__actions/pattern", strings.NewReader(`{"revision":"same-entry","generation":"0","source_revision":"displayed-sources","__cicada_location":"/?panel=patterns"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json")
			request.Header.Set("X-Cicada-Reactive", "1")
			response := httptest.NewRecorder()
			s.serveAction(response, request, "pattern", handler)
			var result action.Result
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			var receipt workspaceProjection
			if err := json.Unmarshal(result.Data, &receipt); err != nil {
				t.Fatal(err)
			}
			if response.Code != 200 || !result.OK || !receipt.Saved || receipt.Revision != "same-entry" || receipt.WriteRevision != "same-entry" || receipt.SourceRevision != readSources || receipt.WriteSourceRevision != "own-sources" || receipt.RefreshRequired != outside {
				t.Fatal("source-only read was confused with our committed project", response.Code, receipt)
			}
		})
	}
}
