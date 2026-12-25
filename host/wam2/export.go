// Package wam2 packages a compiled score as a Web Audio Modules 2 instrument.
package wam2

import (
	"crypto/sha256"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/drum"
	"m31labs.dev/cicada/project"
)

//go:embed *.js *.html *.txt
var assets embed.FS

type Options struct {
	KernelPath            string
	VocalsKernelPath      string
	KeysKernelPath        string
	ModularKernelPath     string
	KeysModularKernelPath string
	SDKPath               string
	MIDITrack             string
}

type macro struct {
	ID       string  `json:"id"`
	Index    int     `json:"index"`
	Default  float64 `json:"defaultValue"`
	SmoothMS float64 `json:"smoothMs"`
}

type manifest struct {
	Version   int               `json:"version"`
	ScoreID   string            `json:"scoreId"`
	Macros    []macro           `json:"macros"`
	Images    map[string]string `json:"images"`
	Setup     map[string][]byte `json:"setup"`
	MIDITrack int               `json:"midiTrack"`
	MIDIPiano bool              `json:"midiPiano"`
	MIDIDrums bool              `json:"midiDrums"`
	DrumNotes []int             `json:"drumNotes"`
	Tempo     float64           `json:"tempo"`
}

// Export creates a new directory. Preparation completes before publication;
// an existing output directory is never overwritten.
func Export(p *project.Project, root, output string, o Options) error {
	if err := project.ValidateProject(p); err != nil {
		return err
	}
	if output == "" {
		return fmt.Errorf("an output directory is required")
	}
	if _, err := os.Stat(output); err == nil {
		return fmt.Errorf("output directory already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	sdk, err := os.ReadFile(filepath.Join(o.SDKPath, "dist", "index.js"))
	if err != nil {
		return fmt.Errorf("read WAM SDK (run make build-wam2): %w", err)
	}
	license, err := os.ReadFile(filepath.Join(o.SDKPath, "src", "RingBuffer_LICENSE.txt"))
	if err != nil {
		return err
	}
	files := map[string][]byte{"sdk.js": sdk, "RingBuffer_LICENSE.txt": license}
	m := manifest{Version: 1, Macros: []macro{}, Images: map[string]string{}, Setup: map[string][]byte{}, MIDITrack: -1, Tempo: float64(p.TempoMilli) / 1000}
	for _, note := range drum.MIDINotes {
		m.DrumNotes = append(m.DrumNotes, int(note))
	}
	if p.Live != nil {
		for i, v := range p.Live.Macros {
			m.Macros = append(m.Macros, macro{v.Name, i, v.Default, v.SmoothMS})
		}
	}
	hash := sha256.New()
	for _, rate := range SampleRates() {
		cfg, image, err := CompileImage(p, root, rate)
		if err != nil {
			return err
		}
		if rate == 48000 {
			track, err := SelectMIDITrack(p, cfg, o.MIDITrack)
			if err != nil {
				return err
			}
			m.MIDITrack = track
			m.MIDIPiano = cfg.Track[track].Kind == engine.VoicePiano
			m.MIDIDrums = cfg.Track[track].Kind == engine.VoiceDrums
		}
		if _, selected := files["kernel.wasm"]; !selected {
			path, target := o.KernelPath, "build-kernel-wasm"
			required := binary.LittleEndian.Uint16(image[30:32])
			modular := binary.LittleEndian.Uint32(image[8:12])&(kernelimage.ModulatorFlag|kernelimage.MacroMappingFlag|kernelimage.InstrumentVibratoFlag|kernelimage.SamplerExpressionFlag|kernelimage.ChorusFlag|kernelimage.GraphLFOFlag) != 0
			if modular && required&kernelimage.KeysCapability != 0 {
				path, target = optionalKernelPath(o.KernelPath, o.KeysModularKernelPath, "cicada-keys-modular.wasm"), "build-keys-modular-wasm"
			} else if modular {
				path, target = optionalKernelPath(o.KernelPath, o.ModularKernelPath, "cicada-modular.wasm"), "build-modular-wasm"
			} else if required&kernelimage.KeysCapability != 0 {
				path, target = optionalKernelPath(o.KernelPath, o.KeysKernelPath, "cicada-keys.wasm"), "build-keys-wasm"
			} else if required&kernelimage.TrackEffectsCapability != 0 {
				path, target = optionalKernelPath(o.KernelPath, o.VocalsKernelPath, "cicada-vocals.wasm"), "build-vocals-wasm"
			}
			kernel, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("read required audio kernel (run make %s): %w", target, err)
			}
			if len(kernel) < 8 || string(kernel[:8]) != "\x00asm\x01\x00\x00\x00" {
				return fmt.Errorf("kernel must be a WebAssembly module")
			}
			files["kernel.wasm"] = kernel
		}
		key := strconv.Itoa(rate)
		name := "score-" + key + ".bin"
		m.Images[key], files[name] = name, image
		hash.Write(image)
		for _, c := range project.LiveCommands(p) {
			encoded, err := cmd.EncodeCommand(c, uint8(len(p.Tracks)))
			if err != nil {
				return err
			}
			m.Setup[key] = append(m.Setup[key], encoded[:]...)
		}
	}
	identity, _ := json.Marshal(m)
	hash.Write(identity)
	m.ScoreID = hex.EncodeToString(hash.Sum(nil))
	descriptor := map[string]any{
		"identifier": "dev.m31labs.cicada." + m.ScoreID[:16], "name": p.Title, "vendor": "Cicada", "version": "1.0.0", "apiVersion": "2.0.0",
		"description": "A Cicada score instrument with live macros and MIDI input.", "website": "https://github.com/odvcencio/cicada", "keywords": []string{"instrument", "score"},
		"isInstrument": true, "hasAudioInput": false, "hasAudioOutput": true, "hasAutomationInput": true, "hasAutomationOutput": false,
		"hasMidiInput": true, "hasMidiOutput": false, "hasMpeInput": false, "hasMpeOutput": false, "hasOscInput": false, "hasOscOutput": false, "hasSysexInput": false, "hasSysexOutput": false,
	}
	if p.Title == "" {
		descriptor["name"] = "Cicada instrument"
	}
	for name, value := range map[string]any{"descriptor.json": descriptor, "score.json": m} {
		data, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return err
		}
		files[name] = append(data, '\n')
	}
	entries, _ := assets.ReadDir(".")
	for _, entry := range entries {
		data, err := assets.ReadFile(entry.Name())
		if err != nil {
			return err
		}
		files[entry.Name()] = data
	}
	parent := filepath.Dir(output)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(parent, ".cicada-wam-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(temp, name), data, 0644); err != nil {
			return err
		}
	}
	return os.Rename(temp, output)
}

// SampleRates are the image sample rates included in each WAM2 export.
func SampleRates() []int { return []int{44100, 48000, 96000} }

// CompileImage is the common WAM2 image preflight and encoder. Keeping the
// resident schedule and portable encoder here makes check --profile wam2 and
// Export reject the same per-rate score.
func CompileImage(p *project.Project, root string, rate int) (*engine.Config, []byte, error) {
	cfg, err := schedule.CompileResident(p, root, rate, 128)
	if err != nil {
		return nil, nil, err
	}
	image, err := kernelimage.Encode(cfg)
	if err != nil {
		return nil, nil, err
	}
	return &cfg, image, nil
}

// SelectMIDITrack chooses the first eligible MIDI track, or validates the
// requested one. It mirrors the WAM2 manifest's live-note input selection.
func SelectMIDITrack(p *project.Project, cfg *engine.Config, requested string) (int, error) {
	selected := -1
	for i, track := range p.Tracks {
		kind := cfg.Track[i].Kind
		eligible := cfg.Track[i].Polyphony == 0 && kind != engine.VoiceAudio
		if requested != "" && track.ID == requested {
			if !eligible {
				return -1, fmt.Errorf("MIDI track requires a live-note voice without graph polyphony")
			}
			return i, nil
		}
		if requested == "" && selected < 0 && eligible {
			selected = i
		}
	}
	if selected < 0 {
		return -1, fmt.Errorf("select a MIDI track with a live-note voice")
	}
	return selected, nil
}

func optionalKernelPath(core, explicit, name string) string {
	if explicit != "" {
		return explicit
	}
	if filepath.Base(core) == name {
		return core
	}
	return filepath.Join(filepath.Dir(core), name)
}
