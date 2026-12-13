package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"m31labs.dev/cicada/audioasset"
	edits "m31labs.dev/cicada/edit"
)

const assetUsage = "usage: cicada asset add <file.wav> [score.cicada] [--name n] [--place --track t [--at @1.1.1]] [--copy] [--write] [--json]"

// assetAddSchema names the format of cicada asset add --json.
const assetAddSchema = "cicada.asset-add.v1"

// assetAddDocument is what cicada asset add --json prints: one document for a
// success and for every failure, with the apply result nested under apply.
type assetAddDocument struct {
	Schema         string         `json:"schema"`
	OK             bool           `json:"ok"`
	Written        bool           `json:"written"`
	Score          string         `json:"score,omitempty"`
	Asset          *assetAddAsset `json:"asset,omitempty"`
	Clip           string         `json:"clip,omitempty"`
	Track          string         `json:"track,omitempty"`
	At             string         `json:"at,omitempty"`
	Copied         bool           `json:"copied"`
	RevisionBefore string         `json:"revision_before,omitempty"`
	RevisionAfter  string         `json:"revision_after,omitempty"`
	Diff           string         `json:"diff,omitempty"`
	Apply          *applyDocument `json:"apply,omitempty"`
	Error          *assetAddError `json:"error,omitempty"`
}

type assetAddAsset struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Frames   int64  `json:"frames"`
	RateHz   int    `json:"rate_hz"`
	Channels int    `json:"channels"`
}

type assetAddError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

type assetAddOptions struct {
	file, score, name          string
	place, copyIn, write, asJS bool
	track, at                  string
}

// assetCommand adds a WAV file to a score as an asset, and optionally as a
// clip placed on an audio track, in one revision-checked edit. It returns 0 on
// success, 1 when the file or the edit is refused, and 2 for a usage error.
func assetCommand(args []string, stdout, stderr io.Writer) int {
	asJSON := hasJSONFlag(args)
	fail := func(code int, kind, message string) int {
		if asJSON {
			_ = writeAgentJSON(stdout, assetAddDocument{Schema: assetAddSchema, Error: &assetAddError{Code: kind, Message: message}})
		} else {
			fmt.Fprintln(stderr, message)
			if code == 2 {
				fmt.Fprintln(stderr, assetUsage)
			}
		}
		return code
	}
	if len(args) == 0 || args[0] != "add" {
		return fail(2, "usage", "asset needs a subcommand: add")
	}
	opts, err := parseAssetAddArgs(args[1:])
	if err != nil {
		return fail(2, "usage", err.Error())
	}
	doc, code := runAssetAdd(opts)
	if opts.asJS {
		if err := writeAgentJSON(stdout, doc); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return code
	}
	if doc.Error != nil {
		fmt.Fprintln(stderr, doc.Error.Message)
		return code
	}
	if doc.Apply != nil {
		fmt.Fprint(stdout, doc.Apply.Diff)
	}
	a := doc.Asset
	verb := "would add"
	if doc.Written {
		verb = "added"
	}
	fmt.Fprintf(stdout, "%s asset %s (%s, %d frames, %d Hz, %d channels)", verb, a.Name, a.Path, a.Frames, a.RateHz, a.Channels)
	if doc.Clip != "" {
		fmt.Fprintf(stdout, ", clip %s", doc.Clip)
	}
	if doc.Track != "" {
		fmt.Fprintf(stdout, ", placed on %s at %s", doc.Track, doc.At)
	}
	fmt.Fprintln(stdout)
	if !doc.Written {
		fmt.Fprintln(stdout, "preview only: add --write to change the score")
	}
	return 0
}

func parseAssetAddArgs(args []string) (assetAddOptions, error) {
	opts := assetAddOptions{}
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			positional = append(positional, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--place":
			opts.place = true
		case "--copy":
			opts.copyIn = true
		case "--write":
			opts.write = true
		case "--json":
			opts.asJS = true
		case "--name", "--track", "--at":
			if !hasValue {
				if i+1 >= len(args) {
					return opts, fmt.Errorf("%s needs a value", name)
				}
				i++
				value = args[i]
			}
			switch name {
			case "--name":
				opts.name = value
			case "--track":
				opts.track = value
			default:
				opts.at = value
			}
		default:
			return opts, fmt.Errorf("unknown asset add flag %q", name)
		}
	}
	if len(positional) == 0 || len(positional) > 2 {
		return opts, errors.New("asset add needs a WAV file and at most one score")
	}
	opts.file = positional[0]
	opts.score = "main.cicada"
	if len(positional) == 2 {
		opts.score = positional[1]
	}
	if opts.place {
		if opts.track == "" {
			return opts, errors.New("--place needs --track")
		}
		if opts.at == "" {
			opts.at = "@1.1.1"
		}
	} else if opts.track != "" || opts.at != "" {
		return opts, errors.New("--track and --at need --place")
	}
	return opts, nil
}

// assetNameFromFile makes a valid asset name from a file's base name.
func assetNameFromFile(file string) string {
	base := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	name := b.String()
	if name == "" || !(name[0] >= 'a' && name[0] <= 'z' || name[0] == '_') {
		name = "a" + name
	}
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// insidePath reports file's path relative to root, slash-separated, when file
// is inside root. Both are resolved through symbolic links first.
func insidePath(root, file string) (string, bool) {
	resolve := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		return p
	}
	rel, err := filepath.Rel(resolve(root), resolve(file))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func runAssetAdd(opts assetAddOptions) (assetAddDocument, int) {
	doc := assetAddDocument{Schema: assetAddSchema, Score: jsonPath(opts.score)}
	refuse := func(kind string, err error) (assetAddDocument, int) {
		doc.OK = false
		doc.Error = &assetAddError{Code: kind, Message: err.Error()}
		return doc, 1
	}
	if _, err := os.Stat(opts.score); err != nil {
		return refuse("read", fmt.Errorf("cannot read the score: %w", err))
	}
	f, err := os.Open(opts.file)
	if err != nil {
		return refuse("read", fmt.Errorf("cannot read the audio file: %w", err))
	}
	defer f.Close()
	header, err := audioasset.ReadWAVHeader(f)
	if err != nil {
		return refuse("not_wav", fmt.Errorf("%s: %w", opts.file, err))
	}
	if header.Channels != 1 && header.Channels != 2 {
		return refuse("not_wav", fmt.Errorf("%s has %d channels; a score takes mono or stereo audio", opts.file, header.Channels))
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return refuse("read", err)
	}
	sum, err := audioasset.SHA256(f)
	if err != nil {
		return refuse("read", err)
	}
	root := filepath.Dir(opts.score)
	if _, manifest, err := scoreEdition(opts.score); err == nil && manifest != "" {
		root = filepath.Dir(manifest)
	}
	rel, inside := insidePath(root, opts.file)
	copyTo := ""
	if !inside {
		if !opts.copyIn {
			return refuse("outside_project", fmt.Errorf("%s is outside the project folder %s; add --copy to copy it to audio/%s", opts.file, jsonPath(root), filepath.Base(opts.file)))
		}
		rel = "audio/" + filepath.Base(opts.file)
		copyTo = filepath.Join(root, filepath.FromSlash(rel))
		if existing, err := os.Open(copyTo); err == nil {
			have, hashErr := audioasset.SHA256(existing)
			existing.Close()
			if hashErr != nil || have != sum {
				return refuse("destination_exists", fmt.Errorf("%s already exists with different content; rename the file or remove that one", rel))
			}
			copyTo = ""
		}
	}
	name := opts.name
	if name == "" {
		name = assetNameFromFile(opts.file)
	}
	intent := &edits.AddAsset{Name: name, Asset: edits.AssetFile{Path: rel, SHA256: sum, Frames: header.Frames, RateHz: header.RateHz, Channels: header.Channels}}
	if opts.place {
		intent.Clip, intent.Track, intent.At = name+"-clip", opts.track, opts.at
	}
	doc.Asset = &assetAddAsset{Name: name, Path: rel, SHA256: sum, Frames: header.Frames, RateHz: header.RateHz, Channels: header.Channels}
	doc.Clip, doc.Track, doc.At = intent.Clip, intent.Track, intent.At

	run := func(write bool) (applyResult, error) {
		before, err := os.ReadFile(opts.score)
		if err != nil {
			return applyResult{path: opts.score}, &applyFailure{stage: "read", err: err}
		}
		// Only a write fills the preconditions (which reads the generation);
		// a preview takes none and tolerates a corrupt publication record.
		env := edits.Envelope{Version: edits.EnvelopeVersion, Revision: edits.Revision(before), Intents: []edits.Intent{intent}}
		if write {
			pre, err := fillWritePreconditions(opts.score, before)
			if err != nil {
				return applyResult{path: opts.score}, &applyFailure{stage: "read", err: err}
			}
			env.RequestID, env.SourceRevision, env.Generation = pre.RequestID, pre.SourceRevision, pre.Generation
		}
		return runApplyEnvelope(opts.score, env, write, "", "", nil)
	}
	// The check behind a preview reads the file at its project path, so an
	// outside file is copied there first. A preview removes that copy again.
	if copyTo != "" {
		if err := copyAssetFile(opts.file, copyTo, sum); err != nil {
			return refuse("copy", err)
		}
	}
	result, err := run(opts.write)
	switch {
	case copyTo == "":
	case opts.write && err == nil && result.written:
		doc.Copied = true
	default:
		_ = os.Remove(copyTo)
	}
	applied := applyResultDocument(result, err)
	doc.Apply = &applied
	doc.Written, doc.Diff = result.written, result.diff
	doc.RevisionBefore, doc.RevisionAfter = result.revisionBefore, result.revisionAfter
	if err != nil {
		doc.Error = &assetAddError{Code: "intent_refused", Message: applied.Error.Message, Field: applied.Error.Field}
		if applied.Error != nil {
			doc.Error.Code = applied.Error.Code
		}
		return doc, 1
	}
	doc.OK = true
	return doc, 0
}

// copyAssetFile copies src to dst through a temporary file beside dst, and
// keeps it only when the bytes copied hash to want.
func copyAssetFile(src, dst, want string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".asset-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	check, err := os.Open(tmp.Name())
	if err != nil {
		return err
	}
	got, err := audioasset.SHA256(check)
	check.Close()
	if err != nil {
		return err
	}
	if got != want {
		return errors.New("the audio file changed while it was copied")
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}
