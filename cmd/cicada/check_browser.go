package main

import (
	"fmt"
	"io"
	"strings"

	"m31labs.dev/cicada/host/kernelimage"
	"m31labs.dev/cicada/host/schedule"
	"m31labs.dev/cicada/host/wam2"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/limits"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
)

// A profile names the limits cicada check enforces. Every score meets the
// desktop profile's, which the project validator applies. The browser profile
// adds the limits of the portable image that cicada wam2 exports.
const (
	profileDesktop = "desktop"
	profileBrowser = "browser"
	profileWAM2    = "wam2"
)

// imageTooLarge starts the encoder's messages for an image over its size limit.
const imageTooLarge = "project image exceeds"

// portableRates are the sample rates of the images cicada wam2 exports and of
// the Game Director manifest. portableRate is the one most hosts run at.
const portableRate = 48_000

var portableRates = []int{portableRate, 44_100, 96_000}
var wam2Rates = wam2.SampleRates()

// browserTrack is one track's share of the portable image's voice budget.
type browserTrack struct {
	ID, Kind string
	Voices   int
}

// browserProfile is what a score takes from the portable image. checkBrowser
// fills it as far as it got, so a refusal can still list the tracks.
type browserProfile struct {
	Tracks     []browserTrack
	Voices     int
	ImageBytes int  // the largest image over portableRates
	AtLeast    bool // the encoder refused the image, so ImageBytes is the audio it holds
	// Band is true when the score needs the band kernel (cicada-band.wasm):
	// more than 32 voices, chords on a sampler, or kit lanes bound to sample
	// packs. Its image holds no PCM; Needs is the sample assets the host
	// fills in before init, and NeedFrames their total length.
	Band       bool
	Needs      int
	NeedFrames int
}

// usesBandFeatures reports whether a compiled score is a sampler band that
// needs the band kernel, and says why. Only a score whose tracks play sample
// packs qualifies: a synth score over the 32 voices of the portable kernel
// stays refused.
func usesBandFeatures(cfg *engine.Config) (reason string) {
	packs := false
	for i := 0; i < cfg.Tracks; i++ {
		spec := &cfg.Track[i]
		packs = packs || spec.Kind == engine.VoicePrepared || kitHasSamplerLane(spec)
	}
	if !packs {
		return ""
	}
	if cfg.MaxVoices > limits.PortableMaxVoices {
		return fmt.Sprintf("%d voices", cfg.MaxVoices)
	}
	for i := 0; i < cfg.Tracks; i++ {
		spec := &cfg.Track[i]
		if kitHasSamplerLane(spec) {
			return "kit lanes bound to sample packs"
		}
		if pack, ok := spec.Prepared.(*engine.PackFactory); ok && pack != nil {
			if pack.Phrasing.Enabled() {
				return "expressive phrasing on recorded samplers"
			}
			if pack.Players > 1 {
				return "recorded sections with multiple players"
			}
			for _, zone := range pack.Zones {
				if zone.Articulation.Recorded() {
					return "recorded sampler articulations"
				}
			}
		}
		if spec.Kind == engine.VoicePrepared && len(cfg.Patterns) == cfg.Tracks {
			for slot := range cfg.Patterns[i].Slots {
				p := &cfg.Patterns[i].Slots[slot]
				for step := uint8(0); step < p.Len; step++ {
					if p.Chords[step].Count > 0 {
						return "chords on a sampler"
					}
				}
			}
		}
	}
	return ""
}

func kitHasSamplerLane(spec *engine.TrackConfig) bool {
	if spec.Kind != engine.VoiceDrums || spec.Kit == nil {
		return false
	}
	for _, lane := range spec.Kit {
		if lane.Kind == engine.KitLaneSampler {
			return true
		}
	}
	return false
}

type wam2Profile struct {
	Tracks    int
	MIDITrack string
	Images    map[int]int
}

func checkWAM2(p *project.Project, root, requestedMIDI string) (wam2Profile, []notation.Diagnostic) {
	profile := wam2Profile{Tracks: len(p.Tracks), Images: map[int]int{}}
	diagnostics := []notation.Diagnostic{}
	refuse := func(rate int, err error) {
		diagnostics = append(diagnostics, notation.Diagnostic{Code: "CICADA-LIMIT", Severity: "error", Message: fmt.Sprintf("WAM2 profile at %d Hz: %v", rate, err), Position: notation.Position{Line: 1, Column: 1}})
	}
	for _, rate := range wam2Rates {
		cfg, image, err := wam2.CompileImage(p, root, rate)
		if err != nil {
			refuse(rate, err)
			break
		}
		profile.Images[rate] = len(image)
		if rate == 48_000 {
			index, err := wam2.SelectMIDITrack(p, cfg, requestedMIDI)
			if err != nil {
				refuse(rate, err)
			} else {
				profile.MIDITrack = p.Tracks[index].ID
			}
		}
	}
	return profile, diagnostics
}

func checkWAM2Score(path string, inspection scoreInspection, midiTrack string, stdout, stderr io.Writer) int {
	profile, diagnostics := checkWAM2(inspection.semantic, inspection.root(path), midiTrack)
	for _, diagnostic := range diagnostics {
		printCheckDiagnostic(stderr, path, inspection.source, diagnostic)
	}
	if len(diagnostics) != 0 {
		return len(diagnostics)
	}
	fmt.Fprintln(stdout, path)
	fmt.Fprintf(stdout, "  WAM2 profile: %d tracks, MIDI input %s\n", profile.Tracks, profile.MIDITrack)
	for _, rate := range wam2Rates {
		fmt.Fprintf(stdout, "    %d Hz image: %d bytes\n", rate, profile.Images[rate])
	}
	return 0
}

// checkBrowser compiles the score as cicada wam2 does, at each rate it exports,
// and encodes the kernel image. The image encoder enforces the limits (16
// tracks, 32 allocated voices, a 2 MiB image, no master processor), so a score
// that passes here is not refused for them at export. A refusal comes back as
// a diagnostic.
func checkBrowser(p *project.Project, root string) (browserProfile, *notation.Diagnostic) {
	var profile browserProfile
	refuse := func(code string, rate int, err error) *notation.Diagnostic {
		scope := "browser profile"
		if rate != portableRate {
			scope += fmt.Sprintf(" at %d Hz", rate)
		}
		return &notation.Diagnostic{Code: code, Severity: "error", Message: scope + ": " + err.Error(), Position: notation.Position{Line: 1, Column: 1}}
	}
	compile := schedule.CompileResident
	if len(packArticulations(root, p)) != 0 {
		compile = schedule.CompileExternal
	}
	for _, rate := range portableRates {
		cfg, err := compile(p, root, rate, 128)
		if err != nil {
			return profile, refuse("CICADA-PARAM", rate, err)
		}
		if profile.Tracks == nil {
			for i, track := range p.Tracks {
				voices := project.TrackVoices(&cfg.Track[i])
				profile.Tracks = append(profile.Tracks, browserTrack{ID: track.ID, Kind: track.Kind, Voices: voices})
				profile.Voices += voices
			}
		}
		var image []byte
		if usesBandFeatures(&cfg) != "" {
			var needs []kernelimage.Need
			image, needs, err = kernelimage.EncodeBand(cfg, kernelimage.Options{ExternalPCM: true})
			profile.Band = true
			if rate == portableRate {
				profile.Needs, profile.NeedFrames = len(needs), 0
				for _, n := range needs {
					profile.NeedFrames += n.Frames
				}
			}
		} else {
			image, err = kernelimage.Encode(cfg)
		}
		if err != nil {
			if strings.Contains(err.Error(), imageTooLarge) {
				// A refused image is not returned. The audio is most of what makes
				// it too big, and the image holds at least that much.
				profile.ImageBytes, profile.AtLeast = max(profile.ImageBytes, residentAudioBytes(&cfg)), true
			}
			return profile, refuse("CICADA-LIMIT", rate, err)
		}
		profile.ImageBytes = max(profile.ImageBytes, len(image))
	}
	return profile, nil
}

// residentAudioBytes is the audio that the kernel image stores: four bytes per
// sample, per channel, of every asset and of every region of a sampler pack.
func residentAudioBytes(cfg *engine.Config) int {
	samples := 0
	for _, asset := range cfg.Assets {
		samples += len(asset.Left) + len(asset.Right)
	}
	counted := map[*float32]bool{} // zones may share a region
	for i := 0; i < cfg.Tracks; i++ {
		pack, ok := cfg.Track[i].Prepared.(*engine.PackFactory)
		if !ok {
			continue
		}
		for _, zone := range pack.Zones {
			for _, pcm := range [][]float32{zone.Region.Left, zone.Region.Right} {
				if len(pcm) > 0 && !counted[&pcm[0]] {
					counted[&pcm[0]] = true
					samples += len(pcm)
				}
			}
		}
	}
	return 4 * samples
}

// checkBrowserScore applies the browser profile to a score that passed the
// desktop checks and lists what each track reserves. It returns the number of
// errors it printed; zero means the score fits.
func checkBrowserScore(path string, inspection scoreInspection, stdout, stderr io.Writer) int {
	// Features the image refuses are all listed first; the image build below
	// stops at its first refusal.
	features, kinds := portableFeatureRefusals(inspection.semantic)
	for i := range features {
		features[i].Position.File = path
		fmt.Fprintln(stderr, features[i].Error())
	}
	profile, refusal := checkBrowser(inspection.semantic, inspection.root(path))
	errors := len(features)
	// An image refusal that repeats a listed feature is not printed again.
	if refusal != nil && !kinds[imageFeatureKind(refusal.Message)] {
		errors++
		// The refusal belongs to the whole score, so it has no source line to show.
		refusal.Position.File = path
		fmt.Fprintln(stderr, refusal.Error())
		if suggestion := checkSuggestion(*refusal); suggestion != "" {
			fmt.Fprintf(stderr, "  %s\n", suggestion)
		}
	}
	if refusal != nil || len(features) > 0 {
		profile.write(stderr)
		return errors
	}
	fmt.Fprintln(stdout, path)
	profile.write(stdout)
	return 0
}

func (profile browserProfile) write(w io.Writer) {
	if len(profile.Tracks) == 0 {
		return
	}
	maxVoices := limits.PortableMaxVoices
	if profile.Band {
		maxVoices = limits.BandMaxVoices
	}
	fmt.Fprintf(w, "  browser profile: %d of %d tracks, %d of %d voices reserved", len(profile.Tracks), limits.PortableMaxTracks, profile.Voices, maxVoices)
	if profile.ImageBytes > 0 {
		bound := ""
		if profile.AtLeast {
			bound = "at least "
		}
		fmt.Fprintf(w, ", image %s%d of %d bytes", bound, profile.ImageBytes, kernelimage.MaxImageBytes)
	}
	fmt.Fprintln(w)
	if profile.Band {
		fmt.Fprintf(w, "  band kernel: needs cicada-band.wasm; the image holds no audio, and the host fills %d sample assets (%.1f s at 48 kHz, %.1f MiB as float32) before it starts\n",
			profile.Needs, float64(profile.NeedFrames)/portableRate, float64(profile.NeedFrames)*4/(1<<20))
	}
	idWidth, kindWidth := len("track"), len("kind")
	for _, track := range profile.Tracks {
		idWidth, kindWidth = max(idWidth, len(track.ID)), max(kindWidth, len(track.Kind))
	}
	fmt.Fprintf(w, "    %-*s  %-*s  voices\n", idWidth, "track", kindWidth, "kind")
	for _, track := range profile.Tracks {
		fmt.Fprintf(w, "    %-*s  %-*s  %6d\n", idWidth, track.ID, kindWidth, track.Kind, track.Voices)
	}
}
