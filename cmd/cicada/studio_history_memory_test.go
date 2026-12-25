package main

import (
	"bytes"
	"fmt"
	"testing"
)

func TestStudioHistorySnapshotSharingIsIsolatedAndBounded(t *testing.T) {
	initial := []byte("score zero")
	h := newStudioHistory(initial)
	after := []byte("score one")
	first := h.recordSourceWrite(initial, after, "first", studioHistoryWriteNew, 0)

	// Recording owns its data, and a returned entry is a defensive copy.
	initial[0] = '!'
	after[0] = '!'
	first.beforeSource[0] = '!'
	first.afterSource[0] = '!'
	stored, ok := h.entry(1)
	if !ok || !bytes.Equal(stored.beforeSource, []byte("score zero")) || !bytes.Equal(stored.afterSource, []byte("score one")) {
		t.Fatalf("history retained caller or returned-entry mutation: %+v", stored)
	}
	stored.beforeSource[0] = '!'
	stored.afterSource[0] = '!'
	stored, ok = h.entry(1)
	if !ok || !bytes.Equal(stored.beforeSource, []byte("score zero")) || !bytes.Equal(stored.afterSource, []byte("score one")) {
		t.Fatalf("entry lookup exposed retained snapshots: %+v", stored)
	}

	secondBefore := []byte("score one")
	secondAfter := []byte("score two")
	h.recordSourceWrite(secondBefore, secondAfter, "second", studioHistoryWriteNew, 0)
	if &h.edits[0].afterSource[0] != &h.edits[1].beforeSource[0] {
		t.Fatal("equal adjacent snapshots were not shared")
	}

	before := secondAfter
	for i := 3; i <= studioEditHistoryLimit+1; i++ {
		after = []byte(fmt.Sprintf("score %d", i))
		h.recordSourceWrite(before, after, "edit", studioHistoryWriteNew, 0)
		before = after
	}
	if len(h.edits) != studioEditHistoryLimit {
		t.Fatalf("history retention = %d, want %d", len(h.edits), studioEditHistoryLimit)
	}
	if _, ok := h.entry(1); ok {
		t.Fatal("discarded entry remained addressable")
	}
	latest, ok := h.entry(studioEditHistoryLimit + 1)
	if !ok || !bytes.Equal(latest.beforeSource, []byte(fmt.Sprintf("score %d", studioEditHistoryLimit))) || !bytes.Equal(latest.afterSource, []byte(fmt.Sprintf("score %d", studioEditHistoryLimit+1))) {
		t.Fatalf("latest history boundary lost after retention: %+v", latest)
	}
	if !bytes.Equal(h.lastSource, latest.afterSource) {
		t.Fatal("current source snapshot diverged from retained history")
	}
}

func BenchmarkStudioHistoryRecordSourceWrites(b *testing.B) {
	const snapshotSize = 16 * 1024
	base := bytes.Repeat([]byte("x"), snapshotSize)
	b.ReportAllocs()
	b.SetBytes(snapshotSize)
	for i := 0; i < b.N; i++ {
		h := newStudioHistory(base)
		before := bytes.Clone(base)
		for edit := 0; edit < studioEditHistoryLimit; edit++ {
			after := bytes.Clone(before)
			after[edit%snapshotSize] = byte('a' + edit%26)
			h.recordSourceWrite(before, after, "benchmark edit", studioHistoryWriteNew, 0)
			before = after
		}
	}
}
