package recording

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"

	"m31labs.dev/cicada/audioasset"
	"m31labs.dev/cicada/host/instrumentpack"
)

// The paths point to this exact upstream commit. Every WAV is also pinned by
// its byte length and SHA-256. Audio stays out of the application binary.
const acousticSourceBase = "https://raw.githubusercontent.com/sgossner/VSCO-2-CE/440300901dfe9275fd84e0b7763af1f8443ae62e/"
const acousticLicense = "https://github.com/sgossner/VSCO-2-CE/blob/440300901dfe9275fd84e0b7763af1f8443ae62e/LICENSE"
const acousticCredit = "Versilian Studios LLC · VS Chamber Orchestra 2 Community Edition"

type AcousticSound struct {
	ID, Name, Family, Detail, Range string
	DownloadBytes                   int64
	low, high, alternates, players  int
	oneShot                         bool
	releaseMS                       float64
	section                         string
}

//go:embed acoustic-sources.json
var acousticSourceJSON []byte

type acousticSource struct {
	Path, SHA256     string
	Bytes            int64
	Root, Layer, Alt int
	Start            int     `json:"start,omitempty"`
	LoopStart        int     `json:"loop_start,omitempty"`
	LoopEnd          int     `json:"loop_end,omitempty"`
	Crossfade        int     `json:"crossfade,omitempty"`
	TuneCents        float64 `json:"tune_cents,omitempty"`
	Gain             float64 `json:"gain,omitempty"` // zero preserves the original recording level
}

var acousticIndex = func() map[string][]acousticSource {
	var data map[string][]acousticSource
	if err := json.Unmarshal(acousticSourceJSON, &data); err != nil {
		panic(err)
	}
	return data
}()

var acousticSounds = []AcousticSound{
	{ID: "cello_section", Name: "Cello section", Family: "Strings", Detail: "Bowed vibrato · two recorded dynamics", Range: "C2–F5", low: 36, high: 77, alternates: 1},
	{ID: "clarinet_staccato", Name: "Staccato clarinet", Family: "Woodwind", Detail: "Short notes · two dynamics and two alternate takes", Range: "D3–F6", low: 50, high: 89, alternates: 2},
	{ID: "concert_flute", Name: "Concert flute", Family: "Woodwind", Detail: "Sustained tone · two dynamics and crossfaded loops", Range: "C4–A6", low: 60, high: 93, alternates: 1, releaseMS: 220},
	{ID: "french_horn", Name: "French horn", Family: "Brass", Detail: "Sustained tone · two dynamics and crossfaded loops", Range: "C2–E4", low: 36, high: 64, alternates: 1, releaseMS: 260},
	{ID: "upright_bass_pizzicato", Name: "Pizzicato upright bass", Family: "Strings", Detail: "Plucked strings · two alternate takes and recorded dynamics across the low register", Range: "E1–B3", low: 28, high: 59, alternates: 2, releaseMS: 105},
	{ID: "marimba", Name: "Marimba", Family: "Mallet percussion", Detail: "Mallet strikes · natural decay", Range: "C3–C7", low: 48, high: 96, alternates: 1, oneShot: true},
	{ID: "violin_pizzicato", Name: "Violin section · pizzicato", Family: "Strings", Detail: "Plucked strings · two alternate takes per dynamic", Range: "G3–D6", low: 55, high: 86, alternates: 2, oneShot: true},
	{ID: "viola_pizzicato", Name: "Viola section · pizzicato", Family: "Strings", Detail: "Plucked strings · two alternate takes per dynamic", Range: "C3–D6", low: 48, high: 86, alternates: 2, oneShot: true},
	{ID: "cello_pizzicato", Name: "Cello section · pizzicato", Family: "Strings", Detail: "Plucked strings · two alternate takes per dynamic", Range: "C2–F5", low: 36, high: 77, alternates: 2, oneShot: true},
	{ID: "violin_spiccato", Name: "Violin section · spiccato", Family: "Strings", Detail: "Bouncing bow · two dynamics with two takes each", Range: "G3–D6", low: 55, high: 86, alternates: 2, oneShot: true},
	{ID: "viola_spiccato", Name: "Viola section · spiccato", Family: "Strings", Detail: "Bouncing bow · two dynamics with two takes each", Range: "C3–D6", low: 48, high: 86, alternates: 2, oneShot: true},
	{ID: "cello_spiccato", Name: "Cello section · spiccato", Family: "Strings", Detail: "Bouncing bow · two dynamics with two takes each", Range: "C2–F5", low: 36, high: 77, alternates: 2, oneShot: true},
	{ID: "violin_tremolo", Name: "Violin section · tremolo", Family: "Strings", Detail: "Repeated bow strokes · crossfaded loops", Range: "G3–D6", low: 55, high: 86, alternates: 1, releaseMS: 270},
	{ID: "viola_tremolo", Name: "Viola section · tremolo", Family: "Strings", Detail: "Repeated bow strokes · crossfaded loops", Range: "C3–D6", low: 48, high: 86, alternates: 1, releaseMS: 270},
	{ID: "cello_tremolo", Name: "Cello section · tremolo", Family: "Strings", Detail: "Repeated bow strokes · crossfaded loops", Range: "C2–F5", low: 36, high: 77, alternates: 1, releaseMS: 270},
	{ID: "violin_section", Name: "Violin section · arco", Family: "Strings", Detail: "Bowed vibrato · crossfaded loops", Range: "G3–D6", low: 55, high: 86, alternates: 1, releaseMS: 270},
	{ID: "viola_section", Name: "Viola section · arco", Family: "Strings", Detail: "Bowed vibrato · crossfaded loops", Range: "C3–D6", low: 48, high: 86, alternates: 1, releaseMS: 270},
	{ID: "concert_oboe", Name: "Oboe", Family: "Woodwind", Detail: "Sustained tone · crossfaded loops", Range: "Bb3–F6", low: 58, high: 89, alternates: 1, releaseMS: 145},
	{ID: "concert_clarinet", Name: "Clarinet", Family: "Woodwind", Detail: "Sustained tone · crossfaded loops", Range: "D3–F6", low: 50, high: 89, alternates: 1, releaseMS: 145},
	{ID: "concert_bassoon", Name: "Bassoon", Family: "Woodwind", Detail: "Sustained tone · crossfaded loops", Range: "Bb1–C5", low: 34, high: 72, alternates: 1, releaseMS: 145},
	{ID: "trumpet_short", Name: "Trumpet · short", Family: "Brass", Detail: "Tongued attacks · alternate takes, up to three dynamics", Range: "G3–Bb5", low: 55, high: 82, alternates: 2, oneShot: true, players: 3},
	{ID: "trumpet_held", Name: "Trumpet · held", Family: "Brass", Detail: "Two dynamics · crossfaded sustain", Range: "G3–Bb5", low: 55, high: 82, alternates: 1, releaseMS: 145, players: 3},
	{ID: "horn_short", Name: "Horn · short", Family: "Brass", Detail: "Tongued attacks · two dynamics and alternate takes", Range: "Bb2–D5", low: 46, high: 74, alternates: 2, oneShot: true, players: 3},
	{ID: "horn_held", Name: "Horn · held", Family: "Brass", Detail: "Open tone · crossfaded sustain", Range: "Bb2–D5", low: 46, high: 74, alternates: 1, releaseMS: 180, players: 3},
	{ID: "trombone_short", Name: "Trombone · short", Family: "Brass", Detail: "Tongued attacks · three dynamics and alternate takes", Range: "E2–F4", low: 40, high: 65, alternates: 2, oneShot: true, players: 3},
	{ID: "trombone_held", Name: "Trombone · held", Family: "Brass", Detail: "Two dynamics · crossfaded sustain", Range: "E2–F4", low: 40, high: 65, alternates: 1, releaseMS: 155, players: 3},
	{ID: "tuba_short", Name: "Tuba · short", Family: "Brass", Detail: "Bass punches · two dynamics and alternate takes", Range: "F1–F3", low: 29, high: 53, alternates: 2, oneShot: true, players: 3},
	{ID: "tuba_held", Name: "Tuba · held", Family: "Brass", Detail: "Round low register · crossfaded sustain", Range: "F1–F3", low: 29, high: 53, alternates: 1, releaseMS: 155, players: 3},
	{ID: "marching_battery", Name: "Marching battery", Family: "Percussion", Detail: "Bass drums, snare, tenors, sticks, rim and crash · alternate strikes", Range: "C2–Eb3", low: 36, high: 51, alternates: 2, oneShot: true, players: 2},
}

func AcousticSounds() []AcousticSound {
	sounds := slices.Clone(acousticSounds)
	for i := range sounds {
		for _, source := range acousticIndex[sounds[i].ID] {
			sounds[i].DownloadBytes += source.Bytes
		}
	}
	for _, section := range []string{"violin", "viola", "cello"} {
		var set AcousticSound
		var size int64
		for _, part := range sounds {
			switch part.ID {
			case section+"_section":
				set = part
			case section+"_pizzicato", section+"_spiccato", section+"_tremolo":
			default:
				continue
			}
			size += part.DownloadBytes
		}
		set.ID, set.section = "orchestral_"+section, section
		set.Name = "Orchestral " + section
		set.Detail = "One track · bowed, pizzicato, spiccato and tremolo"
		set.DownloadBytes = size
		sounds = append(sounds, set)
	}
	return sounds
}

// BuildAcoustic prepares one recorded instrument from its checked public
// sources. It preserves the recorded PCM through the end of each loop.
func BuildAcoustic(ctx context.Context, client *http.Client, id string) (*Pack, error) {
	return prepareAcoustic(id, func(source acousticSource) ([]byte, error) {
		return fetchAcoustic(ctx, client, source)
	})
}

// BuildAcousticFromFS accepts a local VSCO 2 CE tree. The catalog pins apply
// to cached recordings exactly as they do to downloads.
func BuildAcousticFromFS(files fs.FS, id string) (*Pack, error) {
	return prepareAcoustic(id, func(source acousticSource) ([]byte, error) {
		file, err := files.Open(source.Path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return io.ReadAll(io.LimitReader(file, source.Bytes+1))
	})
}

func prepareAcoustic(id string, read func(acousticSource) ([]byte, error)) (*Pack, error) {
	for _, sound := range AcousticSounds() {
		if sound.ID == id {
			if sound.section != "" {
				return buildOrchestralStrings(sound, read)
			}
			return buildAcoustic(sound, acousticIndex[id], read)
		}
	}
	return nil, fmt.Errorf("choose a sound from the acoustic catalog")
}

func (a acousticSource) url() string {
	return acousticSourceBase + (&url.URL{Path: a.Path}).EscapedPath()
}

func fetchAcoustic(ctx context.Context, client *http.Client, source acousticSource) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source.url(), nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sample server returned HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, source.Bytes+1))
}

func buildAcoustic(sound AcousticSound, sources []acousticSource, read func(acousticSource) ([]byte, error)) (*Pack, error) {
	if len(sources) == 0 {
		return nil, fmt.Errorf("%s has no recordings in the acoustic catalog", sound.Name)
	}
	pack := &Pack{Manifest: newManifest(sound.ID, sound.Name+" · "+acousticCredit), Files: make(map[string][]byte)}
	pack.Manifest.Config.Gain = .65
	pack.Manifest.Config.Amp.Release = 160
	if sound.releaseMS > 0 {
		pack.Manifest.Config.Amp.Release = sound.releaseMS
	}
	var roots []int
	layers := make(map[int]int)
	for _, take := range sources {
		if len(roots) == 0 || roots[len(roots)-1] != take.Root {
			roots = append(roots, take.Root)
		}
		layers[take.Root] = max(layers[take.Root], take.Layer+1)
	}
	for i, take := range sources {
		wav, err := read(take)
		if err != nil {
			return nil, fmt.Errorf("read %s recording %d: %w", sound.Name, i+1, err)
		}
		if int64(len(wav)) != take.Bytes || Digest(wav) != take.SHA256 {
			return nil, fmt.Errorf("%s recording %d does not match its catalog pin", sound.Name, i+1)
		}
		header, err := audioasset.ReadWAVHeader(bytes.NewReader(wav))
		if err != nil {
			return nil, fmt.Errorf("read %s WAV: %w", sound.Name, err)
		}
		frames, wavPin := int(header.Frames), take.SHA256
		if take.LoopEnd > 0 && take.LoopEnd < frames {
			frames = take.LoopEnd
			wav = acousticLoopWAV(wav, header, frames)
			wavPin = Digest(wav)
		}
		id := fmt.Sprintf("take_%03d", i+1)
		var compressed bytes.Buffer
		writer, err := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
		if err != nil {
			return nil, err
		}
		_, err = writer.Write(wav)
		if closeErr := writer.Close(); err != nil || closeErr != nil {
			return nil, fmt.Errorf("compress %s recording %d: %v %v", sound.Name, i+1, err, closeErr)
		}
		asset := Asset{ID: id, Path: id + ".wav.gz", SHA256: Digest(compressed.Bytes()), Bytes: int64(compressed.Len()),
			WAVSHA256: wavPin, WAVBytes: int64(len(wav)), Frames: frames, Rate: header.RateHz, Channels: header.Channels,
			SourceURL: take.url(), SourceSHA256: take.SHA256, License: "CC0-1.0", LicenseURL: acousticLicense, Attribution: acousticCredit}
		group, _ := slices.BinarySearch(roots, take.Root)
		low, high := sound.low, sound.high
		if group > 0 {
			low = (roots[group-1]+take.Root)/2 + 1
		}
		if group+1 < len(roots) {
			high = (take.Root + roots[group+1]) / 2
		}
		velocityLow, velocityHigh := take.Layer*127/layers[take.Root]+1, (take.Layer+1)*127/layers[take.Root]
		gain := take.Gain
		if gain == 0 {
			gain = 1
		}
		zone := Zone{Asset: id, Root: take.Root, KeyLow: low, KeyHigh: high, VelocityLow: velocityLow, VelocityHigh: velocityHigh,
			Layer: (velocityLow + velocityHigh) / 2, Group: group + 1, Position: take.Alt, Count: sound.alternates,
			Start: take.Start, End: asset.Frames, Gain: gain, TuneCents: take.TuneCents, OneShot: sound.oneShot,
			Loop: take.LoopEnd != 0, LoopStart: take.LoopStart, LoopEnd: take.LoopEnd, Crossfade: take.Crossfade}
		pack.Files[asset.Path] = compressed.Bytes()
		pack.Manifest.Assets = append(pack.Manifest.Assets, asset)
		pack.Manifest.Zones = append(pack.Manifest.Zones, zone)
	}
	preview := roots[len(roots)/2]
	if sound.ID == "marching_battery" {
		preview = 38 // Snare
	}
	return finishAcoustic(pack, sound, preview)
}

func finishAcoustic(pack *Pack, sound AcousticSound, preview int) (*Pack, error) {
	manifest, err := json.MarshalIndent(pack.Manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	manifest = append(manifest, '\n')
	if _, err := instrumentpack.DecodeManifest(manifest); err != nil {
		return nil, err
	}
	pack.Files["manifest.json"] = manifest
	pack.Pin = Digest(manifest)
	pack.Files["LICENSE.txt"] = []byte(acousticCredit + "\nCC0 1.0 Universal\n" + acousticLicense + "\n")
	pack.Files["instrument.cicada"] = []byte(pack.Starter("manifest.json", preview))
	if sound.section != "" {
		pack.Files["cicada.mod"] = []byte("project " + sound.ID + "\ncicada 2\nentry \"instrument.cicada\"\n")
		pack.Files["instrument.cicada"] = []byte(pack.stringStarter(preview))
	}
	if sound.players > 1 {
		if err := pack.addSection(sound.players, preview); err != nil {
			return nil, err
		}
	}
	return pack, nil
}

// Reads at and beyond LoopEnd wrap in the sampler, including during release.
// Keep the original PCM up to that boundary and update the RIFF chunk sizes.
func acousticLoopWAV(wav []byte, header audioasset.WAVHeader, frames int) []byte {
	pcmBytes := frames * header.Channels * (header.BitDepth / 8)
	data := int(header.DataOffset)
	end := data + pcmBytes
	crop := make([]byte, end+(pcmBytes&1))
	copy(crop, wav[:end])
	binary.LittleEndian.PutUint32(crop[4:], uint32(len(crop)-8))
	binary.LittleEndian.PutUint32(crop[data-4:], uint32(pcmBytes))
	return crop
}
