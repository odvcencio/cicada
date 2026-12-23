package production

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/mastercheck"
	"m31labs.dev/cicada/internal/monitor"
)

// Preview is a read-only audition of a reviewed change. Bar is one-based.
type Preview struct {
	Grooves        []edit.ApplyGroove `json:"grooves,omitempty"`
	Patch          Patch              `json:"patch"`
	Target         Target             `json:"target"`
	Revision       string             `json:"revision"`
	SourceRevision string             `json:"source_revision"`
	Generation     string             `json:"generation"`
	Bar            int                `json:"bar"`
	Bars           int                `json:"bars"`
}

const MaxGrooveParts = 16

// GrooveEnvelope is shared by the session comparison and the reviewed edit.
// Only the stored groove operations can be replayed by the monitor.
func (p Preview) GrooveEnvelope() (edit.Envelope, error) {
	env := edit.Envelope{Version: edit.EnvelopeVersion, Revision: p.Revision, SourceRevision: p.SourceRevision, Generation: p.Generation}
	if p.Target.Mode != "groove" || len(p.Grooves) < 1 || len(p.Grooves) > MaxGrooveParts {
		return env, fmt.Errorf("choose between 1 and %d played parts", MaxGrooveParts)
	}
	seen := map[edit.EntityID]bool{}
	for i := range p.Grooves {
		op := &p.Grooves[i]
		if seen[op.Entity] {
			return env, fmt.Errorf("choose each played pattern once")
		}
		seen[op.Entity] = true
		env.Intents = append(env.Intents, op)
	}
	return env, nil
}

// MonitorPair measures two renders before streaming either of them. Trims
// are metadata only. The original samples remain available for a raw A/B.
func MonitorPair(ctx context.Context, a, b []byte) (monitor.Pair, error) {
	if len(a) > monitor.MaxWaveBytes || len(b) > monitor.MaxWaveBytes {
		return monitor.Pair{}, fmt.Errorf("this preview is too long. Choose fewer bars")
	}
	ra, err := mastercheck.Levels(ctx, bytes.NewReader(a), -14, -1)
	if err != nil {
		return monitor.Pair{}, err
	}
	rb, err := mastercheck.Levels(ctx, bytes.NewReader(b), -14, -1)
	if err != nil {
		return monitor.Pair{}, err
	}
	if ra.SampleRate != rb.SampleRate || ra.Frames != rb.Frames {
		return monitor.Pair{}, fmt.Errorf("the preview renders have different lengths or sample rates")
	}
	match := mastercheck.Compare(ra, rb)
	return monitor.Pair{Schema: monitor.Schema, ABytes: len(a), BBytes: len(b),
		ALUFS: ra.IntegratedLUFS, BLUFS: rb.IntegratedLUFS, PeakA: ra.TruePeakDBTP, PeakB: rb.TruePeakDBTP,
		MatchedLUFS: match.MatchedLUFS, TrimA: match.TrimADB, TrimB: match.TrimBDB, Identical: bytes.Equal(a, b)}, nil
}

func ServePair(w http.ResponseWriter, pair monitor.Pair, a, b []byte) {
	header, err := json.Marshal(pair)
	if err != nil || !pair.Valid() || pair.ABytes != len(a) || pair.BBytes != len(b) {
		http.Error(w, "Invalid preview pair.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(a)+len(b)))
	w.Header().Set(monitor.Header, string(header))
	if _, err := w.Write(a); err == nil {
		_, _ = w.Write(b)
	}
}
