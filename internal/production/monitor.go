package production

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"m31labs.dev/cicada/internal/mastercheck"
	"m31labs.dev/cicada/internal/monitor"
)

// Preview is a read-only audition of a reviewed change. Bar is one-based.
type Preview struct {
	Patch          Patch  `json:"patch"`
	Target         Target `json:"target"`
	Revision       string `json:"revision"`
	SourceRevision string `json:"source_revision"`
	Generation     string `json:"generation"`
	Bar            int    `json:"bar"`
	Bars           int    `json:"bars"`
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
