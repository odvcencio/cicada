package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"m31labs.dev/cicada/host/scoreaudition"
)

func TestAuditionJSONFormattingBudget(t *testing.T) {
	small := scoreaudition.Report{Title: "A song", TargetStyle: &scoreaudition.TargetStyle{Style: "house", Fit: "loose"}}
	want, err := json.MarshalIndent(small, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got, err := marshalAuditionReport(small, false)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("small report did not retain historical indentation: %v", err)
	}
	// This report fits in compact form and exceeds the budget when indented.
	medium := scoreaudition.Report{Bars: make([]scoreaudition.BarReport, 100)}
	base, err := json.Marshal(medium)
	if err != nil {
		t.Fatal(err)
	}
	medium.Title = strings.Repeat("x", auditionJSONBudget-len(base)-100)
	compact, err := json.Marshal(medium)
	if err != nil {
		t.Fatal(err)
	}
	indented, err := json.MarshalIndent(medium, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if len(compact)+1 > auditionJSONBudget || len(indented)+1 <= auditionJSONBudget {
		t.Fatalf("invalid budget fixture: compact %d, indented %d", len(compact), len(indented))
	}
	got, err = marshalAuditionReport(medium, false)
	if err != nil || !bytes.Equal(got, compact) {
		t.Fatalf("report exceeding indentation budget was not compact: %v", err)
	}
	got, err = marshalAuditionReport(medium, true)
	if err != nil || !bytes.Equal(got, indented) {
		t.Fatalf("detail report was not indented: %v", err)
	}
	large := scoreaudition.Report{Title: strings.Repeat("x", auditionJSONBudget)}
	got, err = marshalAuditionReport(large, false)
	if err != nil || bytes.Contains(got, []byte("\n")) {
		t.Fatalf("large report was not compact: %v", err)
	}
}
