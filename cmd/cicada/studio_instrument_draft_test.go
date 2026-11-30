package main

import (
	"bytes"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/instrument"
)

func TestStudioInstrumentDraftRender(t *testing.T) {
	patch, _ := instrument.FindPatch("silk-pluck")
	graph, _ := patch.Source("handmade")
	velocity, err := renderInstrumentDraft(graph, "velocity")
	if err != nil {
		t.Fatal(err)
	}
	info, err := audioasset.ReadWAVHeader(bytes.NewReader(velocity))
	if err != nil || info.RateHz != 48000 || info.Channels != 2 || info.Frames < 4*48000 {
		t.Fatalf("unexpected audition WAV: %+v %v", info, err)
	}
	bright, err := renderInstrumentDraft(strings.Replace(graph, "720Hz", "1900Hz", 1), "velocity")
	if err != nil || bytes.Equal(bright, velocity) {
		t.Fatalf("edited graph did not change the velocity audition: %v", err)
	}
	held, err := renderInstrumentDraft(graph, "sustain")
	if err != nil || bytes.Equal(held, velocity) {
		t.Fatalf("held note did not render a distinct audition: %v", err)
	}
	if _, err := renderInstrumentDraft(graph+"\ntrack unrelated piano {}\n", "velocity"); err == nil {
		t.Fatal("audition accepted a declaration outside the graph")
	}
}

func TestStudioGraphSoundpackRendersKeyAndVelocityAtFixedLength(t *testing.T) {
	patch, _ := instrument.FindPatch("silk-pluck")
	graph, _ := patch.Source("handmade")
	recipe := instrumentpack.GraphRecipe{Version: 1, Declaration: graph, KeyLow: 60, KeyHigh: 72,
		KeyStep: 12, Velocities: []int{32, 96}, HoldMS: 350, ReleaseMS: 100}
	render, err := graphSampleRenderer(recipe)
	if err != nil {
		t.Fatal(err)
	}
	var base []byte
	for _, slot := range [][2]int{{60, 32}, {60, 96}, {72, 32}, {60, 32}} {
		wav, err := render(slot[0], slot[1])
		if err != nil {
			t.Fatal(err)
		}
		info, err := audioasset.ReadWAVHeader(bytes.NewReader(wav))
		if err != nil || info.RateHz != 48000 || info.Channels != 2 || info.Frames != int64(recipe.Frames()) {
			t.Fatalf("unexpected stereo sample geometry: %+v %v", info, err)
		}
		if base == nil {
			base = wav
		} else if bytes.Equal(base, wav) != (slot == [2]int{60, 32}) {
			t.Fatalf("render must change with key and velocity and repeat exactly for %v", slot)
		}
	}
}

func TestStudioInstrumentSampleUsesEditedGraphAndChosenPitch(t *testing.T) {
	patch, _ := instrument.FindPatch("silk-pluck")
	graph, _ := patch.Source("handmade")
	name, original, err := renderInstrumentSample(graph, 60, 90, 400)
	if err != nil || name != "handmade" {
		t.Fatalf("generate sample: %s %v", name, err)
	}
	_, repeat, err := renderInstrumentSample(graph, 60, 90, 400)
	if err != nil || !bytes.Equal(original, repeat) {
		t.Fatalf("same recipe produced a different sample: %v", err)
	}
	for _, changed := range []struct {
		graph string
		root  int
	}{{graph, 72}, {strings.Replace(graph, "720Hz", "1900Hz", 1), 60}} {
		_, audio, err := renderInstrumentSample(changed.graph, changed.root, 90, 400)
		if err != nil || bytes.Equal(original, audio) {
			t.Fatalf("changed recipe did not change the audio: %v", err)
		}
	}
}
