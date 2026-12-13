package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"

	"m31labs.dev/cicada/audioasset"
	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/musictime"
	"m31labs.dev/cicada/project"
)

func (s *studio) placeAudioFile(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision            string
		SourceRevision      string
		SourceRevisionSnake string `json:"source_revision"`
		Path, Name, Track   string
		At                  string
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		studioJSON(w, 400, map[string]string{"error": "choose an audio file, placement name, track and start"})
		return
	}
	if input.SourceRevision == "" {
		input.SourceRevision = input.SourceRevisionSnake
	}
	if input.Revision == "" || input.SourceRevision == "" || !instrumentpack.ValidPath(input.Path) || !strings.EqualFold(path.Ext(input.Path), ".wav") {
		studioJSON(w, 422, map[string]string{"error": "refresh Studio and choose a WAV inside this project"})
		return
	}
	state := studioEdit{Revision: input.Revision, SourceRevision: input.SourceRevision, Action: "place-audio"}
	s.applyPreparedIntents(w, state, edits.Envelope{}, edits.ParamWriterAuto, func(source []byte, opts *edits.Options) (edits.Envelope, error) {
		var env edits.Envelope
		plan, err := opts.Compiler.Compile(source, nil)
		if err != nil {
			return env, err
		}
		score, _, err := project.LoadScore(s.path, map[string][]byte{s.path: source})
		if err != nil || score == nil {
			return env, fmt.Errorf("the current score could not be read for audio placement")
		}
		rootPath, err := studioProjectRoot(s.path)
		if err != nil {
			return env, err
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			return env, err
		}
		defer root.Close()
		file, err := root.Open(input.Path)
		if err != nil {
			return env, err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 512<<20 {
			return env, fmt.Errorf("choose a stereo WAV under 512 MiB")
		}
		header, err := audioasset.ReadWAVHeader(file)
		if err != nil {
			return env, err
		}
		if header.Channels != 2 {
			return env, fmt.Errorf("choose a stereo WAV for timeline placement")
		}
		meter := score.MeterMap()
		start, err := musictime.MusicalTicks(meter, input.At, true)
		if err != nil {
			return env, err
		}
		tempo, err := project.NewTempoMap(meter, header.RateHz, int64(plan.TempoMilli), plan.TempoChanges)
		if err != nil {
			return env, err
		}
		endFrame := tempo.SampleAtTick(start) + header.Frames
		end := tempo.TickAtSample(endFrame)
		if tempo.SampleAtTick(end) < endFrame {
			end++
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return env, err
		}
		pin, err := audioasset.SHA256(file)
		if err != nil {
			return env, err
		}
		if !plan.HasArrange {
			env.Intents = append(env.Intents, &edits.ConvertSongToArrange{})
		}
		env.Intents = append(env.Intents, &edits.PlaceSamplerPrint{Name: input.Name, Track: input.Track, At: input.At,
			Asset:       edits.PrintAsset{Path: input.Path, SHA256: pin, Frames: header.Frames, RateHz: header.RateHz},
			LengthTicks: end - start, PreserveEdges: true})
		return env, nil
	}, func(_ *edits.Result) error { return r.Context().Err() }, nil)
}
