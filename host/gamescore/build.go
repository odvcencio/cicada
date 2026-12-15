// Package gamescore compiles a Cicada project into the score pack a GoSX game
// ships (see sdk/gosxhost). It runs at build time; the browser runs only the
// kernel module and the pack.
package gamescore

import (
	"encoding/binary"
	"fmt"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/sdk/gosxhost"
)

// Build compiles p, whose assets resolve against root, into a pack for an
// AudioContext running at rate (44100, 48000 or 96000 Hz). The project needs a
// live block: its states, macros and stingers become the pack's control
// manifest. A score the GoSX host cannot play (its meter is not 4/4) is
// refused by name.
func Build(p *project.Project, root string, rate int) (*gosxhost.Pack, error) {
	pack, _, _, err := build(p, root, rate, kernelimage.Options{})
	return pack, err
}

// BuildBand compiles p for the band kernel (gosxhost.KernelBand): up to 128
// voices, chords on sampler tracks and kit lanes bound to sample packs. With
// external set, the image holds no PCM; the pack's Needs list the sample
// assets the host must put in the kernel before init, under the IDs a
// sample bank lists (see kernelimage.Need).
func BuildBand(p *project.Project, root string, rate int, external bool) (*gosxhost.Pack, error) {
	pack, _, _, err := build(p, root, rate, kernelimage.Options{Band: true, ExternalPCM: external})
	return pack, err
}

// BuildBandAssets is BuildBand with external PCM that also returns the assets
// the pack needs, with their PCM, for a bank builder.
func BuildBandAssets(p *project.Project, root string, rate int) (*gosxhost.Pack, []kernelimage.Need, error) {
	pack, needs, _, err := build(p, root, rate, kernelimage.Options{Band: true, ExternalPCM: true})
	return pack, needs, err
}

// BandBuildReport summarises one band build: the pack, the external assets
// it needs (exactly those EncodeBand collected while writing the image,
// attack packs included), and counts of the band-substrate features the
// compiled score uses.
type BandBuildReport struct {
	Pack             *gosxhost.Pack
	Needs            []kernelimage.Need
	Kernel           uint8
	Capabilities     uint32
	ImageBytes       int
	BrassSections    int
	ChimeVoices      int
	BatteryLanes     int
	AcousticGraphs   int
	ExternalPCMBytes uint64
}

// BuildBandReport builds p for the band kernel like BuildBand and reports
// what the image carries: its kernel flavour and capability mask, its size,
// how many brass sections, chime voices, battery lanes and acoustic graphs
// the compiled score uses, and the total bytes of external PCM the host
// must supply from the Needs list.
func BuildBandReport(p *project.Project, root string, rate int, external bool) (BandBuildReport, error) {
	pack, needs, cfg, err := build(p, root, rate, kernelimage.Options{Band: true, ExternalPCM: external})
	if err != nil {
		return BandBuildReport{}, err
	}
	report := BandBuildReport{
		Pack:         pack,
		Needs:        needs,
		Kernel:       pack.Kernel,
		Capabilities: pack.RequiredCapabilities,
		ImageBytes:   len(pack.Image),
	}
	for track := 0; track < cfg.Tracks && track < len(cfg.Track); track++ {
		spec := &cfg.Track[track]
		switch spec.Kind {
		case engine.VoiceBrassSection:
			report.BrassSections++
		case engine.VoiceBandChimes:
			report.ChimeVoices++
		}
		if (spec.Kind == engine.VoiceGraph || spec.Kind == engine.VoiceGraphPoly) && spec.Graph.Flags != 0 {
			report.AcousticGraphs++
		}
		if spec.Kit != nil {
			for i := range spec.Kit {
				if spec.Kit[i].Kind == engine.KitLaneBattery {
					report.BatteryLanes++
				}
				if spec.Kit[i].Program.Flags != 0 {
					report.AcousticGraphs++
				}
			}
		}
	}
	for _, need := range needs {
		channels := uint64(1)
		if need.Stereo {
			channels = 2
		}
		report.ExternalPCMBytes += uint64(need.Frames) * channels * 4
	}
	return report, nil
}

func build(p *project.Project, root string, rate int, opts kernelimage.Options) (*gosxhost.Pack, []kernelimage.Need, engine.Config, error) {
	if tracks := len(p.Tracks); tracks > limits.PortableMaxTracks {
		return nil, nil, engine.Config{}, fmt.Errorf("a browser kernel supports at most %d tracks, and this score has %d (cicada check --profile browser lists them)", limits.PortableMaxTracks, tracks)
	}
	surface, err := project.DirectorSurfaceOf(p, rate)
	if err != nil {
		return nil, nil, engine.Config{}, err
	}
	compile := schedule.CompileResident
	if opts.Band && opts.ExternalPCM {
		compile = schedule.CompileExternal
	}
	cfg, err := compile(p, root, rate, 128)
	if err != nil {
		return nil, nil, engine.Config{}, err
	}
	var image []byte
	var needs []kernelimage.Need
	if opts.Band {
		image, needs, err = kernelimage.EncodeBand(cfg, opts)
	} else {
		image, err = kernelimage.Encode(cfg)
	}
	if err != nil {
		return nil, nil, cfg, err
	}
	info, err := gosxhost.ParseCIC1Info(image)
	if err != nil {
		return nil, nil, cfg, err
	}
	pack := &gosxhost.Pack{
		SampleRate:           rate,
		TempoMilli:           info.TempoMilli,
		RequiredCapabilities: info.RequiredCapabilities,
		Kernel:               KernelFlavor(image),
		Image:                image,
		Surface:              surface,
	}
	if opts.Band {
		pack.Kernel = gosxhost.KernelBand
		pack.RequiredCapabilities |= kernelimage.CapabilityBand
	}
	for _, n := range needs {
		pack.Needs = append(pack.Needs, gosxhost.Need{ID: n.ID, Rate: uint32(n.Rate), Frames: uint32(n.Frames), Stereo: n.Stereo})
	}
	// Refuse here, by name, a pack the GoSX host cannot play (a metered
	// score) instead of writing a pack that only fails inside GoSX.
	if err := pack.Check(gosxhost.DefaultBackend()); err != nil {
		return nil, nil, cfg, err
	}
	return pack, needs, cfg, nil
}

// ImageCapabilities is the kernel capability mask an image needs: the 16 bits
// its header lists, plus the bits that image versions 15 to 18 imply, plus
// gosxhost.CapabilityMeters when the header's meter flag (bit 7 of the flags
// word) is set. A 4/4 image gains no bit, so its packs keep their existing
// masks and bytes. An image without a valid CIC1 header needs nothing here
// and yields 0 rather than panicking on a short slice; Build above already
// refuses such an image.
func ImageCapabilities(image []byte) uint32 {
	info, err := gosxhost.ParseCIC1Info(image)
	if err != nil {
		return 0
	}
	return info.RequiredCapabilities
}

// KernelFlavor picks the smallest kernel module that runs the image, by the
// same rule cicada wam2 uses.
func KernelFlavor(image []byte) uint8 {
	required := binary.LittleEndian.Uint16(image[30:32])
	modular := binary.LittleEndian.Uint32(image[8:12])&(kernelimage.ModulatorFlag|kernelimage.MacroMappingFlag|kernelimage.InstrumentVibratoFlag|kernelimage.SamplerExpressionFlag|kernelimage.ChorusFlag|kernelimage.GraphLFOFlag) != 0
	switch {
	case modular && required&kernelimage.KeysCapability != 0:
		return gosxhost.KernelKeysModular
	case modular:
		return gosxhost.KernelModular
	case required&kernelimage.KeysCapability != 0:
		return gosxhost.KernelKeys
	case required&kernelimage.TrackEffectsCapability != 0:
		return gosxhost.KernelVocals
	}
	return gosxhost.KernelCore
}
