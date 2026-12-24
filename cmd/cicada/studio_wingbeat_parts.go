package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"

	"m31labs.dev/cicada/host/capture"
	"m31labs.dev/cicada/internal/wingbeat"
	"m31labs.dev/cicada/project"
)

// The program identifies a numbered set. A route name may itself end in
// "-001", so never infer splitting from the name of an input alone.
func legacyLaneFiles(dir *os.Root) ([]string, error) {
	d, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(wingbeat.MaxTrackFiles + 3)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(names) > wingbeat.MaxTrackFiles+2 {
		return nil, fmt.Errorf("too many files in recording folder")
	}
	split := slices.Contains(names, "program-001.wav")
	slices.Sort(names)
	var files []string
	if !split {
		files = append(files, "program.wav")
		for _, name := range names {
			if inputFile.MatchString(name) {
				files = append(files, name)
			}
		}
		return files, nil
	}
	// Reconstruct the writer's part-major order, including every WAV. Gaps,
	// duplicate targets and mixed layouts are rejected in scanParts.
	for _, name := range names {
		if strings.HasSuffix(name, ".wav") {
			if len(name) < 9 || name[len(name)-8] != '-' {
				return nil, fmt.Errorf("unexpected split WAV %s", name)
			}
			files = append(files, name)
		}
	}
	slices.SortStableFunc(files, func(a, b string) int {
		key := func(s string) string {
			prefix := s[:len(s)-8]
			if prefix == "program" {
				prefix = ""
			}
			return s[len(s)-8:] + prefix
		}
		return strings.Compare(key(a), key(b))
	})
	return files, nil
}

// scanParts checks all dimensions and ordering before any PCM is retained.
// Every row in the manifest has one stereo program followed by the same
// inputs in the same order, with exactly the program's frame count.
func (g *laneGroup) scanParts(dir *os.Root, p *project.Project, files []string) ([]int64, error) {
	if len(files) < 2 || len(files) > wingbeat.MaxTrackFiles {
		return nil, fmt.Errorf("choose a multitrack export")
	}
	width := len(files)
	split := files[0] == "program-001.wav"
	if split {
		width = slices.Index(files, "program-002.wav")
	}
	if width < 2 || width > capture.MaxInputChannels+1 || len(files)%width != 0 {
		return nil, fmt.Errorf("missing or incomplete multitrack part")
	}
	g.Parts = len(files) / width
	seen := map[string]bool{}
	var stamps []int64
	for part := 0; part < g.Parts; part++ {
		suffix := ".wav"
		if split {
			suffix = fmt.Sprintf("-%03d.wav", part+1)
		}
		row := files[part*width : (part+1)*width]
		if row[0] != "program"+suffix {
			return nil, fmt.Errorf("expected program%s", suffix)
		}
		program, err := readLaneHeader(dir, row[0])
		if err != nil {
			return nil, err
		}
		if part == 0 {
			g.Rate = program.RateHz
		}
		if program.Channels != 2 || program.RateHz != g.Rate || program.Frames > math.MaxUint32-g.Frames {
			return nil, fmt.Errorf("invalid stereo program %s", row[0])
		}
		g.Frames += program.Frames
		g.PartFrames = append(g.PartFrames, program.Frames)
		channels := 0
		for i, file := range row[1:] {
			stem, ok := strings.CutSuffix(file, suffix)
			match := inputFile.FindStringSubmatch(stem + ".wav")
			if !ok || match == nil {
				return nil, fmt.Errorf("invalid input part %s", file)
			}
			name := laneTarget(p, match[1]+match[2])
			if part == 0 {
				if seen[name] {
					return nil, fmt.Errorf("two inputs target %s", name)
				}
				seen[name] = true
				g.Tracks = append(g.Tracks, inputLane{Track: name, File: file})
			} else if stem+"-001.wav" != g.Tracks[i].File {
				return nil, fmt.Errorf("unexpected input order or name %s", file)
			}
			lane := &g.Tracks[i]
			h, err := readLaneHeader(dir, file)
			if err != nil {
				return nil, err
			}
			channels += h.Channels
			if channels > capture.MaxInputChannels || h.Frames != program.Frames || h.RateHz != g.Rate || (part > 0 && lane.Channels != h.Channels) {
				return nil, fmt.Errorf("unaligned input %s", file)
			}
			info, err := dir.Stat(file)
			if err != nil {
				return nil, err
			}
			stamps = append(stamps, info.ModTime().UnixNano(), info.Size())
			lane.Channels = h.Channels
			lane.Files = append(lane.Files, file)
			lane.parts = append(lane.parts, project.Asset{Format: "wav", Frames: h.Frames, Channels: h.Channels, RateHz: g.Rate})
		}
	}
	return stamps, nil
}
