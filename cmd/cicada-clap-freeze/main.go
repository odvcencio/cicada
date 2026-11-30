// cicada-clap-freeze renders a score track with a desktop CLAP instrument
// through a separate worker and publishes the resulting portable WAV.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"time"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/smf"
)

const rate = 48000

type event struct {
	frame int64
	midi  [3]byte
	id    uint32
}

type pluginDescriptor struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Vendor   string   `json:"vendor"`
	Version  string   `json:"version"`
	Features []string `json:"features"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "cicada-clap-freeze:", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("cicada-clap-freeze", flag.ContinueOnError)
	track := flags.String("track", "", "score track whose note events drive the instrument")
	plugin := flags.String("plugin", "", "path to a trusted CLAP shared library")
	id := flags.String("id", "", "instrument ID to use when the file contains multiple instruments")
	list := flags.Bool("list", false, "list plugin IDs and features in the given file")
	state := flags.String("state", "", "optional raw CLAP state file")
	wav := flags.String("o", "", "new stereo WAV output path")
	tail := flags.Duration("tail", 2*time.Second, "time to let the instrument ring after the song")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *plugin == "" {
		return fmt.Errorf("choose a trusted CLAP file with -plugin")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	workerPath := filepath.Join(filepath.Dir(self), "cicada-clap-worker")
	path, err := filepath.Abs(*plugin)
	if err != nil {
		return err
	}
	pluginPin, err := fileDigest(path)
	if err != nil {
		return fmt.Errorf("read plugin: %w", err)
	}
	if *list {
		if flags.NArg() != 0 || *track != "" || *wav != "" || *id != "" || *state != "" {
			return fmt.Errorf("list plugins with -list -plugin FILE")
		}
		plugins, err := listPlugins(workerPath, path)
		if err != nil {
			return err
		}
		currentPin, err := fileDigest(path)
		if err != nil || currentPin != pluginPin {
			return fmt.Errorf("the plugin file changed during inspection")
		}
		return json.NewEncoder(output).Encode(map[string]any{"plugin": path, "plugin_sha256": pluginPin, "plugins": plugins})
	}
	if flags.NArg() != 1 || *track == "" || filepath.Ext(*wav) != ".wav" || *wav == ".wav" || *tail < 0 || *tail > 30*time.Second {
		return fmt.Errorf("use -track TRACK -plugin FILE [-id ID] -o FILE.wav SCORE.cicada and a tail from 0 to 30s")
	}
	out, err := filepath.Abs(*wav)
	if err != nil {
		return err
	}
	for _, file := range []string{out, out + ".clap-state"} {
		if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("choose a new output path; %s already exists or cannot be checked", file)
		}
	}
	if *id == "" {
		plugins, err := listPlugins(workerPath, path)
		if err != nil {
			return err
		}
		*id, err = chooseInstrument(plugins)
		if err != nil {
			return err
		}
	}
	score, diagnostics, err := project.LoadScore(flags.Arg(0), nil)
	if err != nil {
		return err
	}
	if err := scoreError(diagnostics); err != nil {
		return err
	}
	p, diagnostics := project.FromScore(score)
	if err := scoreError(diagnostics); err != nil {
		return err
	}
	if p == nil {
		return fmt.Errorf("score could not be compiled")
	}
	events, frames, err := schedule(p, *track, *tail)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(out), ".cicada-freeze-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	input, raw, savedState := filepath.Join(dir, "schedule"), filepath.Join(dir, "audio"), filepath.Join(dir, "state")
	if err := writeSchedule(input, frames, events); err != nil {
		return err
	}
	preset := "-"
	if *state != "" {
		preset, err = filepath.Abs(*state)
		if err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	worker := exec.CommandContext(ctx, workerPath, path, *id, input, preset, raw, savedState)
	worker.Stderr = os.Stderr
	report, err := worker.Output()
	if err != nil {
		return fmt.Errorf("the offline plugin worker stopped: %w", err)
	}
	var result struct {
		Plugin       string `json:"plugin"`
		PluginID     string `json:"plugin_id"`
		PluginSHA256 string `json:"plugin_sha256"`
		Track        string `json:"track"`
		WAV          string `json:"wav"`
		WAVSHA256    string `json:"wav_sha256"`
		Frames       int64  `json:"frames"`
		Rate         int    `json:"rate"`
		Latency      uint32 `json:"latency_frames"`
		NoteDialect  string `json:"note_dialect"`
		State        string `json:"state,omitempty"`
		StateSHA256  string `json:"state_sha256,omitempty"`
	}
	lines := bytes.Split(bytes.TrimSpace(report), []byte{'\n'})
	if err := json.Unmarshal(lines[len(lines)-1], &result); err != nil {
		return fmt.Errorf("the offline plugin worker did not report a result")
	}
	currentPin, err := fileDigest(path)
	if err != nil || currentPin != pluginPin {
		return fmt.Errorf("the plugin file changed during the render")
	}
	stagedWAV := filepath.Join(dir, "freeze.wav")
	if err := writeWAV(stagedWAV, raw, frames); err != nil {
		return err
	}
	result.Plugin, result.PluginID, result.PluginSHA256 = path, *id, pluginPin
	result.WAV, result.Track, result.Rate, result.Frames = out, *track, rate, frames
	result.WAVSHA256, err = fileDigest(stagedWAV)
	if err != nil {
		return err
	}
	if _, err := os.Stat(savedState); err == nil {
		result.State = out + ".clap-state"
		result.StateSHA256, err = fileDigest(savedState)
		if err != nil {
			return err
		}
		if err := os.Link(savedState, result.State); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Link(stagedWAV, out); err != nil {
		if result.State != "" {
			_ = os.Remove(result.State)
		}
		return err
	}
	return json.NewEncoder(output).Encode(result)
}

func listPlugins(worker, path string) ([]pluginDescriptor, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, worker, "--list", path)
	command.Stderr = os.Stderr
	data, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("the plugin inspector stopped: %w", err)
	}
	lines := bytes.Split(bytes.TrimSpace(data), []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		var response struct {
			Plugins []pluginDescriptor `json:"plugins"`
		}
		if json.Unmarshal(lines[i], &response) == nil && response.Plugins != nil {
			return response.Plugins, nil
		}
	}
	return nil, fmt.Errorf("the worker did not report plugin IDs. Rebuild both CLAP helpers together")
}

func chooseInstrument(plugins []pluginDescriptor) (string, error) {
	if len(plugins) == 1 {
		return plugins[0].ID, nil
	}
	var chosen []string
	for _, plugin := range plugins {
		for _, feature := range plugin.Features {
			if feature == "instrument" {
				chosen = append(chosen, plugin.ID)
				break
			}
		}
	}
	if len(chosen) == 1 {
		return chosen[0], nil
	}
	return "", fmt.Errorf("inspect this file with -list, then choose an instrument with -id")
}

func scoreError(ds []notation.Diagnostic) error {
	for _, d := range ds {
		if d.Severity == "error" {
			return fmt.Errorf("%s: %s", d.Code, d.Message)
		}
	}
	return nil
}

func schedule(p *project.Project, track string, tail time.Duration) ([]event, int64, error) {
	index := -1
	for i, t := range p.Tracks {
		if t.ID == track {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, 0, fmt.Errorf("unknown track %q", track)
	}
	midi, err := smf.FromProject(p, 0)
	if err != nil {
		return nil, 0, err
	}
	chunk := midi.Tracks[index+1]
	if len(chunk.Notes) == 0 {
		return nil, 0, fmt.Errorf("track %s has no scheduled notes", track)
	}
	clock, err := project.NewTempoMap(p.MeterMap(), rate, int64(p.TempoMilli), project.SongTempoChanges(p))
	if err != nil {
		return nil, 0, err
	}
	frame := clock.SampleAtTick
	songEnd := p.SongEndTick()
	if p.Arrange != nil {
		songEnd = 0
		for _, place := range p.Arrange.Placements {
			songEnd = max(songEnd, place.AtTick+place.LengthTicks)
		}
	}
	if len(chunk.Groups) > 0 || len(chunk.Events) > 0 {
		return nil, 0, fmt.Errorf("the CLAP pilot accepts notes and velocity; shared gestures and MIDI controller lanes require an external host")
	}
	events := make([]event, 0, 2*len(chunk.Notes))
	frames := frame(songEnd) + int64(tail)*rate/int64(time.Second)
	for i, n := range chunk.Notes {
		if n.Gesture != nil {
			return nil, 0, fmt.Errorf("the CLAP pilot accepts notes and velocity; per-note gestures require an external host")
		}
		start, end := frame(n.Tick), frame(n.Tick+n.Dur)
		end = max(start+1, end)
		frames = max(frames, end+1)
		id := uint32(i + 1)
		events = append(events, event{frame: start, midi: [3]byte{0x90 | n.Chan, n.Note, n.Vel}, id: id}, event{frame: end, midi: [3]byte{0x80 | n.Chan, n.Note, 0}, id: id})
	}
	if frames > 300*rate || len(events) > 2000000 {
		return nil, 0, fmt.Errorf("the CLAP pilot supports at most five minutes and two million events")
	}
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.frame == b.frame {
			return a.midi[0]&0xf0 < b.midi[0]&0xf0 // release before retrigger
		}
		return a.frame < b.frame
	})
	return events, frames, nil
}

func writeSchedule(path string, frames int64, events []event) error {
	var buf bytes.Buffer
	buf.WriteString("CICCLAP2")
	var data [16]byte
	binary.LittleEndian.PutUint32(data[:4], rate)
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(events)))
	binary.LittleEndian.PutUint64(data[8:16], uint64(frames))
	buf.Write(data[:])
	for _, e := range events {
		binary.LittleEndian.PutUint64(data[:8], uint64(e.frame))
		copy(data[8:11], e.midi[:])
		binary.LittleEndian.PutUint32(data[11:15], e.id)
		buf.Write(data[:15])
	}
	return os.WriteFile(path, buf.Bytes(), 0600)
}

func writeWAV(path, raw string, frames int64) (err error) {
	data, err := os.Open(raw)
	if err != nil {
		return err
	}
	defer data.Close()
	info, err := data.Stat()
	if err != nil || info.Size() != frames*8 {
		return fmt.Errorf("the worker returned the wrong number of audio frames")
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	var header [44]byte
	copy(header[:], "RIFF")
	copy(header[8:], "WAVEfmt ")
	copy(header[36:], "data")
	binary.LittleEndian.PutUint32(header[4:], uint32(info.Size()+36))
	binary.LittleEndian.PutUint32(header[16:], 16)
	binary.LittleEndian.PutUint16(header[20:], 3)
	binary.LittleEndian.PutUint16(header[22:], 2)
	binary.LittleEndian.PutUint32(header[24:], rate)
	binary.LittleEndian.PutUint32(header[28:], rate*8)
	binary.LittleEndian.PutUint16(header[32:], 8)
	binary.LittleEndian.PutUint16(header[34:], 32)
	binary.LittleEndian.PutUint32(header[40:], uint32(info.Size()))
	if _, err := out.Write(header[:]); err != nil {
		return err
	}
	_, err = io.Copy(out, data)
	return err
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s needs a regular file", path)
	}
	return audioasset.SHA256(f)
}
