package render

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/host/instrumentpack"
	"m31labs.dev/cicada/internal/buildinfo"
	"m31labs.dev/cicada/notation"
)

// PackProvenance records one sampler pack a render used: its sampler, the
// manifest as the score spells it, the manifest's SHA-256, the root it
// resolved under, and the first asset's licence and source. Absent fields
// are omitted so a score without packs records no packs at all.
type PackProvenance struct {
	Sampler        string `json:"sampler"`
	Manifest       string `json:"manifest"`
	ManifestSHA256 string `json:"manifest_sha256,omitempty"`
	ResolvedRoot   string `json:"resolved_root,omitempty"`
	License        string `json:"license,omitempty"`
	SourceURL      string `json:"source_url,omitempty"`
	SourceSHA256   string `json:"source_sha256,omitempty"`
}

// BuildProvenance records the binary that rendered and the roots it chose:
// buildinfo version, revision and sound revision, plus the asset and pack
// roots ResolveRoots picked and which option named the asset root.
type BuildProvenance struct {
	Version       string `json:"version"`
	Revision      string `json:"revision,omitempty"`
	Modified      bool   `json:"modified,omitempty"`
	SoundRevision int    `json:"sound_revision"`
	AssetRoot     string `json:"asset_root,omitempty"`
	PackRoot      string `json:"pack_root,omitempty"`
	RootSource    string `json:"root_source,omitempty"`
}

// ResolveRoots is the one precedence every render path uses: an explicit
// AssetRoot, then AssetDir, then the working directory ("cwd"). The pack
// root is PackRoot when set, else the asset root. Both roots are returned
// as clean absolute paths, so a render cannot drift when the process moves.
func ResolveRoots(opts Options) (assetRoot, packRoot, rootSource string) {
	switch {
	case opts.AssetRoot != "":
		assetRoot, rootSource = opts.AssetRoot, "asset_root"
	case opts.AssetDir != "":
		assetRoot, rootSource = opts.AssetDir, "asset_dir"
	default:
		assetRoot, rootSource = ".", "cwd"
	}
	packRoot = opts.PackRoot
	if packRoot == "" {
		packRoot = assetRoot
	}
	return cleanAbs(assetRoot), cleanAbs(packRoot), rootSource
}

func cleanAbs(path string) string {
	if path == "" {
		return path
	}
	path = filepath.Clean(path)
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// ProvenanceFor builds the BuildProvenance for one render's options.
func ProvenanceFor(opts Options) *BuildProvenance {
	assetRoot, packRoot, source := ResolveRoots(opts)
	info := buildinfo.Current()
	return &BuildProvenance{
		Version: info.Version, Revision: info.Revision, Modified: info.Modified,
		SoundRevision: info.SoundRevision, AssetRoot: assetRoot, PackRoot: packRoot, RootSource: source,
	}
}

// BuildProvenanceFor is ProvenanceFor returning the value.
func BuildProvenanceFor(opts Options) BuildProvenance { return *ProvenanceFor(opts) }

// PackProvenanceFor records each pack sampler of score, in declaration
// order. It reads manifests only (through instrumentpack.Open, which checks
// the pin) and never decodes audio; a pack that cannot be read still gets an
// entry naming its sampler and manifest, with the hash and root left for the
// render's own refusal to explain. It returns nil for a score without packs.
func PackProvenanceFor(score *notation.Score, opts Options) []PackProvenance {
	if score == nil {
		return nil
	}
	assetRoot, packRoot, _ := ResolveRoots(opts)
	var out []PackProvenance
	for _, sampler := range score.Samplers {
		if sampler.Pack == "" {
			continue
		}
		out = append(out, packProvenance(sampler.Name, sampler.Pack, sampler.SHA256, assetRoot, packRoot))
	}
	return out
}

func packProvenance(sampler, manifest, pin, assetRoot, packRoot string) PackProvenance {
	entry := PackProvenance{Sampler: sampler, Manifest: manifest}
	// Prefer the asset root; fall back to a distinct pack root, mirroring
	// instrumentpack.ResolvePackPath's confinement and pin check.
	roots := []string{assetRoot}
	if filepath.Clean(packRoot) != filepath.Clean(assetRoot) {
		roots = append(roots, packRoot)
	}
	for _, root := range roots {
		pack, err := instrumentpack.Open(root, manifest, pin)
		if err != nil {
			continue
		}
		entry.ResolvedRoot = root
		if data, rerr := readManifestBytes(root, manifest); rerr == nil {
			sum := sha256.Sum256(data)
			entry.ManifestSHA256 = hex.EncodeToString(sum[:])
		}
		if assets := pack.Manifest().Assets; len(assets) > 0 {
			entry.License = assets[0].License
			entry.SourceURL = assets[0].SourceURL
			entry.SourceSHA256 = assets[0].SourceSHA256
		}
		return entry
	}
	return entry
}

func readManifestBytes(root, manifest string) ([]byte, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	defer r.Close()
	f, err := r.Open(manifest)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readAllLimited(f)
}
