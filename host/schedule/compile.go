// Package schedule prepares assets and the shared immutable event schedule
// outside native, WASM, and offline render callbacks.
package schedule

import (
	"fmt"
	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/host/sampleasset"
	"m31labs.dev/cicada/host/schedule/rules"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/kernel/voice/sample"
	"m31labs.dev/cicada/project"
	"slices"
)

// Options tune a native compile.
type Options struct {
	// PackRoot is the fallback root for sampler packs. Assets always resolve
	// under the root passed to CompileWithOptions. Empty uses that same root.
	PackRoot string
	// MaxResidentPCM caps the decoded float32 PCM, in bytes, of all sampler
	// packs in the project. Zero selects the default cap: 1 GiB
	// (instrumentpack.DefaultMaxResidentPCM), unless the process changed it with
	// instrumentpack.SetDefaultMaxResidentPCM. The cap is counted from the pack
	// manifests before any audio is read, and a pack that takes the total past
	// it is refused with an *instrumentpack.ResidentPCMError that names the cap
	// and the size. The cap does not apply to CompileResident.
	MaxResidentPCM int64
}

// Compile prepares a project for native playback and offline export. Sampler
// pack PCM does not count against the 64 MiB resident budget. The packs share
// one cap instead, which Compile leaves at the default;
// CompileWithOptions sets it.
//
// Each pack is decoded once per process. A later Compile, from a play reload,
// a Studio request or an audition, reuses the PCM that an earlier one decoded
// (see instrumentpack.Pack.LoadShared), so the process holds one copy of a
// pack however many scores built from it are alive.
func Compile(p *project.Project, root string, rate, block int) (engine.Config, error) {
	return CompileWithOptions(p, root, rate, block, Options{})
}

// CompileWithOptions is Compile with a chosen cap on sampler pack PCM.
func CompileWithOptions(p *project.Project, root string, rate, block int, opts Options) (engine.Config, error) {
	packCap, err := instrumentpack.NewResidentCap(opts.MaxResidentPCM)
	if err != nil {
		return engine.Config{}, err
	}
	return compile(p, root, opts.PackRoot, rate, block, modeNative, packCap)
}

// CompileResident retains the bounded PCM kernel-image/browser path. Native
// playback and offline exports use Compile to page long arrangement clips and
// to hold sampler packs outside the 64 MiB budget. Here the assets and the
// packs share that budget.
func CompileResident(p *project.Project, root string, rate, block int) (engine.Config, error) {
	return compile(p, root, "", rate, block, modeResident, nil)
}

// CompileExternal prepares a portable score for EncodeBand with ExternalPCM.
// Clips stay resident within the browser budget. The host opens sampler
// packs under its own PCM cap before the encoder selects the required takes.
func CompileExternal(p *project.Project, root string, rate, block int) (engine.Config, error) {
	cap, err := instrumentpack.NewResidentCap(0)
	if err != nil {
		return engine.Config{}, err
	}
	return compile(p, root, "", rate, block, modeExternal, cap)
}

// Validate applies the rules that CompileWithOptions applies, without reading
// audio. It builds the engine configuration, counts the packs' declared PCM
// against the cap, and checks that each pack manifest matches its pin and each
// pack's audio files are present at their declared sizes. It decodes no PCM,
// loads no asset and leaves the shared pack cache as it was, so it can answer
// on every request (Studio asks on each one) without holding a copy of the
// audio. What it cannot see is damage inside a file: a pack whose audio is
// corrupt, or one that cannot play at the output rate, passes here and is
// refused when it is decoded.
//
// The rules are those of package rules, which reads the packs through a
// rules.Packs; here that is the pack manifests in root, on disk.
func Validate(p *project.Project, root string, rate, block int, opts Options) error {
	packCap, err := instrumentpack.NewResidentCap(opts.MaxResidentPCM)
	if err != nil {
		return err
	}
	return rules.Validate(p, rate, block, diskPacks{root: root, packRoot: opts.PackRoot, cap: packCap})
}

// ValidateEngine is Validate for a project that ValidateProject has accepted
// and that has not changed since (rules.ValidateEngine): the rules of a
// native schedule compile on the host's files, with the engine built by
// build. A project.State passes it as its rules (StateRules).
func ValidateEngine(p *project.Project, root string, rate, block int, opts Options, build project.EngineBuilder) error {
	packCap, err := instrumentpack.NewResidentCap(opts.MaxResidentPCM)
	if err != nil {
		return err
	}
	return rules.ValidateEngine(p, rate, block, diskPacks{root: root, packRoot: opts.PackRoot, cap: packCap}, build)
}

// StateRules are the rules Studio's edit service and cicada apply apply to
// every compiled state: the schedule rules at 48 kHz in blocks of 128 frames,
// on the host's files, as Studio checks a score before it writes it.
func StateRules(p *project.Project, sources *project.Sources, build project.EngineBuilder) error {
	return ValidateEngine(p, sources.Root, 48000, 128, Options{}, build)
}

// diskPacks checks sampler packs from their manifests in the project folder,
// counting each against one compile's cap, as a native compile opens them.
type diskPacks struct {
	root     string
	packRoot string
	cap      *instrumentpack.ResidentCap
}

// samplerRoot gives validation and decoding the same asset-first lookup.
// Only a missing manifest permits a fallback to the separate pack folder.
func samplerRoot(root, packRoot, path, pin string) (string, error) {
	if packRoot == "" || packRoot == root {
		return root, nil
	}
	resolved, _, _, err := instrumentpack.ResolvePackPath(root, packRoot, path, pin)
	return resolved, err
}

func (d diskPacks) Check(path, pin string) error {
	root, err := samplerRoot(d.root, d.packRoot, path, pin)
	if err != nil {
		return err
	}
	pack, err := d.cap.Open(root, path, pin)
	if err != nil {
		return err
	}
	return pack.CheckFiles()
}

// compileMode separates the target engine and where its samples live.
type compileMode uint8

const (
	modeNative   compileMode = iota // native playback and export; packs under the cap
	modeResident                    // browser image and WAM2; assets and packs share 64 MiB
	modeExternal                    // portable clips, external instrument bank
)

// compile builds the engine configuration. On the native path each sampler
// pack counts against packCap, from its manifest, before its audio is read; on
// the resident path packCap is nil and the packs count against
// rules.ResidentBudget together with the assets. Validate applies the same
// rules without reading audio (package rules).
func compile(p *project.Project, root, packRoot string, rate, block int, mode compileMode, packCap *instrumentpack.ResidentCap) (engine.Config, error) {
	if err := project.ValidateProject(p); err != nil {
		return engine.Config{}, err
	}
	if !p.NeedsSampleEngine() {
		if mode != modeNative {
			return project.CompilePortableEngine(p, rate, block)
		}
		return project.CompileEngine(p, rate, block)
	}
	forceResident := mode != modeNative
	assets := make([]engine.AudioAsset, len(p.Assets))
	var resident int64
	streamable := rules.StreamableAssets(p)
	var streamAssets []project.Asset
	var streamIDs []uint32
	for i, a := range p.Assets {
		stream, bytes, err := rules.PlaceAsset(a, !forceResident && streamable[a.Name], resident)
		if err != nil {
			return engine.Config{}, err
		}
		if stream {
			id := uint32(i + 1)
			assets[i] = engine.AudioAsset{SampleRate: a.RateHz, Frames: a.Frames, StreamID: id}
			streamAssets = append(streamAssets, a)
			streamIDs = append(streamIDs, id)
			continue
		}
		region, err := sampleasset.LoadRegion(root, a, 0, a.Frames, 60, false)
		if err != nil {
			return engine.Config{}, err
		}
		assets[i] = engine.AudioAsset{Left: region.Left, Right: region.Right, SampleRate: region.SampleRate}
		resident += bytes
	}
	var streaming engine.StreamingFactory
	if len(streamAssets) > 0 {
		plan, err := sampleasset.PrepareStreamPlan(root, streamAssets, streamIDs)
		if err != nil {
			return engine.Config{}, err
		}
		streaming = plan
	}
	var cfg engine.Config
	var err error
	if mode != modeNative {
		cfg, err = project.CompilePortableEngineWithAssets(p, rate, block, assets)
	} else {
		cfg, err = project.CompileEngineWithAssets(p, rate, block, assets)
	}
	if err != nil {
		return cfg, err
	}
	cfg.Streaming = streaming
	packs := map[string]*engine.PackFactory{}
	use := func(sampler project.Sampler, prepared *instrumentpack.Prepared) {
		config := prepared.Manifest.Config
		config.Voices = sampler.Voices
		if sampler.AttackMS != nil {
			config.Amp.Attack = *sampler.AttackMS
		}
		if sampler.DecayMS != nil {
			config.Amp.Decay = *sampler.DecayMS
		}
		if sampler.Sustain != nil {
			config.Amp.Sustain = *sampler.Sustain
		}
		if sampler.ReleaseMS != nil {
			config.Amp.Release = *sampler.ReleaseMS
		}
		packs[sampler.Name] = &engine.PackFactory{Zones: prepared.Zones, Config: config, Players: sampler.Players,
			Phrasing: sample.Phrasing{PressureDepth: sampler.PressureDepth, Independence: sampler.Independence, Breath: sampler.Breath}}
	}
	// On the native path every pack is opened and counted against the cap first,
	// from its manifest. No audio is decoded until the whole project is known to
	// fit, so a project over the cap is refused without allocating any of it.
	type openedPack struct {
		sampler project.Sampler
		pack    *instrumentpack.Pack
	}
	var opened []openedPack
	for _, sampler := range p.Samplers {
		if sampler.Pack == "" {
			continue
		}
		packDir, err := samplerRoot(root, packRoot, sampler.Pack, sampler.SHA256)
		if err != nil {
			return engine.Config{}, err
		}
		switch mode {
		case modeResident:
			prepared, err := instrumentpack.LoadAtRate(packDir, sampler.Pack, sampler.SHA256, rate)
			if err != nil {
				return engine.Config{}, err
			}
			// Immutable regions count once even when several zones share an asset.
			if bytes := prepared.ResidentPCMBytes(); resident+bytes > rules.ResidentBudget {
				return engine.Config{}, rules.NewResidentBudgetError("sampler "+sampler.Name, bytes, resident)
			}
			resident += prepared.ResidentPCMBytes()
			use(sampler, prepared)
		default:
			pack, err := packCap.Open(packDir, sampler.Pack, sampler.SHA256)
			if err != nil {
				return engine.Config{}, err
			}
			opened = append(opened, openedPack{sampler, pack})
		}
	}
	for _, o := range opened {
		// The PCM is the copy that every compile in the process shares.
		prepared, err := o.pack.LoadShared(rate, packCap.Limit())
		if err != nil {
			return engine.Config{}, err
		}
		use(o.sampler, prepared)
	}
	// Lanes of an authored kit that bind a sampler share that sampler's pack,
	// loaded and counted once above, whether or not a track plays it directly.
	for ti := range p.Tracks {
		kit := cfg.Track[ti].Kit
		if kit == nil {
			continue
		}
		for lane := range kit {
			if kit[lane].Kind != engine.KitLaneSampler {
				continue
			}
			pack := packs[kit[lane].Sampler]
			if pack == nil {
				return engine.Config{}, fmt.Errorf("track %s: kit lane %d needs sampler %s, which has no loaded pack", p.Tracks[ti].ID, lane, kit[lane].Sampler)
			}
			if pack.Phrasing.Enabled() {
				return cfg, fmt.Errorf("kit lanes cannot use pitched sampler phrasing")
			}
			if pack.Players > 1 {
				return cfg, fmt.Errorf("kit lanes need a single-player sampler")
			}
			kit[lane].Pack = pack
		}
	}
	for ti, track := range p.Tracks {
		if pack := packs[track.Kind]; pack != nil {
			cfg.Track[ti].Kind = engine.VoicePrepared
			if pack.Players > 1 {
				// A separate seed for each track prevents two sections using
				// the same pack from locking to identical takes and timing.
				section := *pack
				for i := 0; i < len(track.ID); i++ {
					section.Config.Humanize.Seed = (section.Config.Humanize.Seed ^ uint64(track.ID[i])) * 1099511628211
				}
				pack = &section
			}
			cfg.Track[ti].Prepared = pack
			cfg.Track[ti].Sample = nil
		}
	}
	// Kit lanes now carry their packs, whose whole voice pools the engine
	// reserves; size the capacity from the attached voices.
	voices := 0
	for ti := 0; ti < cfg.Tracks; ti++ {
		voices += project.TrackVoices(&cfg.Track[ti])
	}
	cfg.MaxVoices = max(cfg.MaxVoices, voices)
	resident, err = prepareWarps(&cfg, p, root, resident, forceResident)
	if err != nil {
		return engine.Config{}, err
	}
	if err := reverseClips(&cfg, p, root, resident); err != nil {
		return engine.Config{}, err
	}
	return cfg, nil
}

// reverseClips gives each reversed entry of the clip plan its own audio: the
// clip's region read backwards, appended to cfg.Assets once for each distinct
// asset and region. The engine then plays the entry forwards, from the offset
// the plan holds. Reversing comes before the offset. The copies are resident in
// both modes and count against the resident budget, on top of resident bytes.
func reverseClips(cfg *engine.Config, p *project.Project, root string, resident int64) error {
	plan, err := project.ClipPlan(p)
	if err != nil {
		return err
	}
	reversing := false
	for _, c := range plan {
		reversing = reversing || c.Reverse
	}
	if !reversing {
		return nil
	}
	if len(cfg.Clips) != len(plan) {
		return fmt.Errorf("the engine clip table has %d entries but the clip plan has %d, so reversed clips cannot be matched to their entries", len(cfg.Clips), len(plan))
	}
	assets := make(map[string]project.Asset, len(p.Assets))
	for _, a := range p.Assets {
		assets[a.Name] = a
	}
	type region struct {
		asset      string
		start, end int64
	}
	// Group the reversed regions by asset, in order of first use, so one asset
	// is decoded at a time: its decode is dropped before the next asset's.
	var order []string
	byAsset := map[string][]region{}
	for _, c := range plan {
		if !c.Reverse {
			continue
		}
		key := region{c.Asset, c.RegionStart, c.RegionStart + c.EndFrame}
		if _, seen := byAsset[c.Asset]; !seen {
			order = append(order, c.Asset)
		}
		if !slices.Contains(byAsset[c.Asset], key) {
			byAsset[c.Asset] = append(byAsset[c.Asset], key)
		}
	}
	reversed := map[region]uint16{}
	names := map[region]string{}
	for _, c := range plan {
		if c.Reverse {
			names[region{c.Asset, c.RegionStart, c.RegionStart + c.EndFrame}] = c.Clip
		}
	}
	for _, name := range order {
		a := assets[name]
		var loaded sample.Region
		for n, key := range byAsset[name] {
			bytes := (key.end - key.start) * int64(a.Channels) * 4
			if len(cfg.Assets) >= 65535 || bytes <= 0 || bytes > rules.ResidentBudget-resident || a.Frames > sampleasset.FrameLimit(a) {
				return fmt.Errorf("clip %s: reverse needs a clip region short enough to hold in memory; its %d frames of asset %s take %.1f MiB of the %d MiB resident budget, which has %.1f MiB free", names[key], key.end-key.start, name, float64(bytes)/(1<<20), rules.ResidentBudget>>20, float64(max(0, rules.ResidentBudget-resident))/(1<<20))
			}
			if n == 0 {
				var err error
				if loaded, err = loadRegion(root, a, 0, 0, 60, false); err != nil {
					return fmt.Errorf("clip %s: %w", names[key], err)
				}
			}
			audio := engine.AudioAsset{Left: reverseFrames(loaded.Left[key.start:key.end]), SampleRate: loaded.SampleRate}
			if loaded.Right != nil {
				audio.Right = reverseFrames(loaded.Right[key.start:key.end])
			}
			resident += bytes
			reversed[key] = uint16(len(cfg.Assets))
			cfg.Assets = append(cfg.Assets, audio)
		}
		loaded = sample.Region{} // drop this asset's decode before the next
	}
	for i, c := range plan {
		if c.Reverse {
			cfg.Clips[i].Asset = reversed[region{c.Asset, c.RegionStart, c.RegionStart + c.EndFrame}]
		}
	}
	return nil
}

// loadRegion reads an asset's PCM; tests count the reads through it.
var loadRegion = sampleasset.LoadRegion

func reverseFrames(in []float32) []float32 {
	out := make([]float32, len(in))
	for i, v := range in {
		out[len(in)-1-i] = v
	}
	return out
}
