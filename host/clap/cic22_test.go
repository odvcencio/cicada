//go:build !tinygo

package clap

import "testing"

// Excess attacks in an over-limit batch are dropped and counted, while
// every note-off (release) still fits and keeps its relative order.
func TestCIC22FitStreamEventsDropsAttacksNotReleases(t *testing.T) {
	s := &Slot{}
	var events []Event
	for i := 0; i < maxStreamEvents+512; i++ {
		events = append(events, Event{Kind: EventMIDI, ID: uint32(i + 1), MIDI: [3]byte{0x90, 60, 100}})
	}
	// Releases interleaved at the end must survive the fit.
	for i := 0; i < 64; i++ {
		events = append(events, Event{Kind: EventMIDI, ID: uint32(9000 + i), MIDI: [3]byte{0x80, 60, 0}})
	}
	events = append(events, Event{Kind: EventParam, ID: 7, Value: 0.5})

	kept := s.fitStreamEvents(events)
	if len(kept) > maxStreamEvents {
		t.Fatalf("kept %d events, limit %d", len(kept), maxStreamEvents)
	}
	offs, params := 0, 0
	for _, ev := range kept {
		if ev.Kind == EventMIDI && ev.MIDI[0] == 0x80 {
			offs++
		}
		if ev.Kind == EventParam {
			params++
		}
	}
	if offs != 64 || params != 1 {
		t.Fatalf("kept %d releases and %d params, want 64 and 1", offs, params)
	}
	if dropped := s.DroppedEvents(); dropped == 0 {
		t.Fatal("dropped attacks were not counted")
	}
}

// QueueEvent reports overflow instead of silently discarding.
func TestCIC22QueueEventOverflowIsExplicit(t *testing.T) {
	s := &Slot{}
	for i := 0; i < maxStreamEvents; i++ {
		if !s.QueueEvent(Event{Kind: EventParam, ID: uint32(i)}) {
			t.Fatalf("event %d rejected before the queue was full", i)
		}
	}
	if s.QueueEvent(Event{Kind: EventParam, ID: 9999}) {
		t.Fatal("event beyond capacity accepted")
	}
	if s.DroppedEvents() != 1 {
		t.Fatalf("DroppedEvents = %d, want 1", s.DroppedEvents())
	}
}
