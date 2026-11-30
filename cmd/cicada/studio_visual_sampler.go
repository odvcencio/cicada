package main

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"

	"m31labs.dev/cicada/host/audition"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/padsampler"
	"m31labs.dev/cicada/host/recording"
	"m31labs.dev/cicada/kernel/voice/sample"
)

func (s *studio) visualSample(w http.ResponseWriter, r *http.Request) {
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	wav, err := io.ReadAll(http.MaxBytesReader(w, r.Body, recording.MaxInputBytes))
	if err != nil {
		studioJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "Choose a WAV up to 64 MiB."})
		return
	}
	a, err := recording.ImportVisualSample(root, r.URL.Query().Get("name"), wav)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	studioJSON(w, http.StatusOK, a)
}

func (s *studio) visualMapSource(w http.ResponseWriter, r *http.Request) {
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	q := r.URL.Query()
	source, err := recording.ReadVisualMap(root, q.Get("manifest"), q.Get("sha256"))
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	studioJSON(w, http.StatusOK, map[string]string{"source": string(source)})
}

type visualMapRequest struct {
	Source   string `json:"source"`
	Note     int    `json:"note,omitempty"`
	Velocity int    `json:"velocity,omitempty"`
	Zone     *int   `json:"zone,omitempty"`
}

func readVisualMapRequest(w http.ResponseWriter, r *http.Request) (visualMapRequest, bool) {
	var input visualMapRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, recording.VisualMapRequestLimit))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil || d.Decode(new(any)) != io.EOF || len(input.Source) > instrumentpack.MaxManifestBytes {
		studioJSON(w, http.StatusBadRequest, map[string]string{"error": "Send one valid sample-map request."})
		return input, false
	}
	return input, true
}

func (s *studio) visualMapSeal(w http.ResponseWriter, r *http.Request) {
	input, ok := readVisualMapRequest(w, r)
	if !ok {
		return
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	name, path, pin, err := recording.SaveVisualMap(root, []byte(input.Source))
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	studioJSON(w, http.StatusOK, map[string]string{"name": name, "manifest": path, "sha256": pin})
}

func (s *studio) visualMapAudition(w http.ResponseWriter, r *http.Request) {
	input, ok := readVisualMapRequest(w, r)
	if !ok {
		return
	}
	if input.Note < 0 || input.Note > 127 || input.Velocity < 1 || input.Velocity > 127 {
		visualSamplerError(w, fmt.Errorf("choose a MIDI key and a velocity from 1 to 127"))
		return
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	pack, err := recording.OpenVisualMap(root, []byte(input.Source))
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	const rate = 48000
	prepared, err := pack.DecodeUnadmitted()
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	gate := rate / 2
	if input.Zone != nil {
		if *input.Zone < 0 || *input.Zone >= len(prepared.Zones) {
			visualSamplerError(w, fmt.Errorf("choose a zone from the current sample map"))
			return
		}
		zone := prepared.Zones[*input.Zone]
		zone.Count, zone.Position, zone.Release = 1, 0, false
		prepared.Zones = []sample.Zone{zone}
		if zone.Region.Loop {
			gate = 2 * rate
		}
	}
	voice, err := prepared.New(rate)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	handle, err := voice.NoteOn(uint8(input.Note), uint8(input.Velocity))
	if err != nil {
		visualSamplerError(w, fmt.Errorf("no sample covers %s at velocity %d", recording.NoteName(input.Note), input.Velocity))
		return
	}
	frames := gate + 3*rate/2
	a := audition.Audio{Rate: rate, Left: make([]float32, frames), Right: make([]float32, frames)}
	voice.Render(a.Left[:gate], a.Right[:gate])
	voice.NoteOff(handle)
	voice.Render(a.Left[gate:], a.Right[gate:])
	wav, err := padsampler.WAV(a)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "audio/wav")
	_, _ = w.Write(wav)
}

func (s *studio) visualWaveform(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Asset recording.Asset `json:"asset"`
		Start int             `json:"start"`
		End   int             `json:"end"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if err := d.Decode(&input); err != nil || d.Decode(new(any)) != io.EOF {
		visualSamplerError(w, fmt.Errorf("send one sample and its waveform window"))
		return
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	peaks, err := recording.VisualWaveform(root, input.Asset, input.Start, input.End)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	studioJSON(w, http.StatusOK, peaks)
}

func (s *studio) exportVisualSoundpack(w http.ResponseWriter, r *http.Request) {
	input, ok := readVisualMapRequest(w, r)
	if !ok {
		return
	}
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	f, err := os.CreateTemp("", "cicada-soundpack-export-*")
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()
	name, err := recording.WriteVisualSoundpack(f, root, []byte(input.Source))
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	info, err := f.Stat()
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, io.NewSectionReader(f, 0, info.Size()))
}

func (s *studio) importVisualSoundpack(w http.ResponseWriter, r *http.Request) {
	root, err := studioProjectRoot(s.path)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	f, err := os.CreateTemp("", "cicada-soundpack-upload-*")
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()
	size, err := io.Copy(f, http.MaxBytesReader(w, r.Body, recording.VisualSoundpackLimit))
	if err != nil {
		visualSamplerError(w, fmt.Errorf("could not read the soundpack up to %d MiB: %w", recording.VisualSoundpackLimit>>20, err))
		return
	}
	name, manifest, pin, err := recording.ImportVisualSoundpack(root, f, size)
	if err != nil {
		visualSamplerError(w, err)
		return
	}
	if r.URL.Query().Get("library") == "1" {
		source, err := recording.ReadVisualMap(root, manifest, pin)
		if err == nil {
			_, err = saveLibrarySoundpack(root, source)
		}
		if err != nil {
			visualSamplerError(w, fmt.Errorf("keep the imported soundpack in the library: %w", err))
			return
		}
	}
	studioJSON(w, http.StatusOK, map[string]string{"id": name, "manifest": manifest, "sha256": pin, "description": "Imported from a Cicada soundpack"})
}

func visualSamplerError(w http.ResponseWriter, err error) {
	studioJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
}
