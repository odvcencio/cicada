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
	low, high, alternates           int
	oneShot                         bool
	releaseMS                       float64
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
}

func AcousticSounds() []AcousticSound {
	sounds := slices.Clone(acousticSounds)
	for i := range sounds {
		for _, source := range acousticIndex[sounds[i].ID] {
			sounds[i].DownloadBytes += source.Bytes
		}
	}
	return sounds
}

// BuildAcoustic prepares one recorded instrument from its checked public
// sources. It preserves the recorded PCM through the end of each loop.
func BuildAcoustic(ctx context.Context, client *http.Client, id string) (*Pack, error) {
	for _, sound := range acousticSounds {
		if sound.ID == id {
			return buildAcoustic(sound, acousticIndex[id], func(source acousticSource) ([]byte, error) {
				return fetchAcoustic(ctx, client, source)
			})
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
		zone := Zone{Asset: id, Root: take.Root, KeyLow: low, KeyHigh: high, VelocityLow: velocityLow, VelocityHigh: velocityHigh,
			Layer: (velocityLow + velocityHigh) / 2, Group: group + 1, Position: take.Alt, Count: sound.alternates,
			Start: take.Start, End: asset.Frames, Gain: 1, TuneCents: take.TuneCents, OneShot: sound.oneShot,
			Loop: take.LoopEnd != 0, LoopStart: take.LoopStart, LoopEnd: take.LoopEnd, Crossfade: take.Crossfade}
		pack.Files[asset.Path] = compressed.Bytes()
		pack.Manifest.Assets = append(pack.Manifest.Assets, asset)
		pack.Manifest.Zones = append(pack.Manifest.Zones, zone)
	}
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
	pack.Files["instrument.cicada"] = []byte(pack.Starter("manifest.json", roots[len(roots)/2]))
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
