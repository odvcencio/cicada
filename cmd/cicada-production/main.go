// cicada-production builds editable production projects and measures WAV masters.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/internal/mastercheck"
	"m31labs.dev/cicada/internal/production"
	"m31labs.dev/cicada/project"
)

const schema = "cicada.production.v1"

type artifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

type response struct {
	Blank          *production.Patch       `json:"blank,omitempty"`
	Stages         []production.StageSpec  `json:"stages,omitempty"`
	Code           string                  `json:"share_code,omitempty"`
	Inserts        []string                `json:"inserts,omitempty"`
	MaxInserts     int                     `json:"max_inserts,omitempty"`
	ReferenceInput string                  `json:"reference_input,omitempty"`
	Reference      *mastercheck.Report     `json:"reference,omitempty"`
	Comparison     *mastercheck.Comparison `json:"comparison,omitempty"`
	Edit           *edit.Envelope          `json:"edit,omitempty"`
	Schema         string                  `json:"schema"`
	OK             bool                    `json:"ok"`
	Kind           string                  `json:"kind,omitempty"`
	Error          string                  `json:"error,omitempty"`
	Presets        []production.Patch      `json:"presets,omitempty"`
	Chains         map[string][]string     `json:"chains,omitempty"`
	Instruments    []string                `json:"instruments,omitempty"`
	Patch          *production.Patch       `json:"patch,omitempty"`
	Score          string                  `json:"score,omitempty"`
	Artifact       *artifact               `json:"artifact,omitempty"`
	Input          string                  `json:"input,omitempty"`
	Master         *mastercheck.Report     `json:"master,omitempty"`
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage")
	fmt.Fprintln(w, "  cicada-production -list")
	fmt.Fprintln(w, "  cicada-production -preset blank|ID|-patch FILE [-share] [-wav FILE.wav|-zip FILE.zip]")
	fmt.Fprintln(w, "  cicada-production -preset ID|-patch FILE -borrow FILE -part voice|rack [-share]")
	fmt.Fprintln(w, "  FILE may be JSON, a ZIP or a text file with a patch code. Use - for stdin.")
	fmt.Fprintln(w, "  cicada-production -preset ID|-patch FILE -mode new|voice|rack -track NAME [-prefix NAME] [-dropparams] [-acceptchanges] [-score FILE] [-keepphrase] [-keepmaster]")
	fmt.Fprintln(w, "  -keepphrase and -keepmaster require -score FILE. Phrase timing fits two bars of the session meter.")
	fmt.Fprintln(w, "  cicada-production -check FILE.wav [-reference REF.wav] [-target -14] [-ceiling -1]")
	fmt.Fprintln(w, "Results are JSON. Output files must not already exist.")
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			usage(os.Stderr)
			return
		}
		_ = json.NewEncoder(os.Stdout).Encode(response{Schema: schema, Error: err.Error()})
		os.Exit(1)
	}
}

func run(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("cicada-production", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	list := flags.Bool("list", false, "list available presets, chains and instruments")
	share := flags.Bool("share", false, "include a portable patch code")
	borrow := flags.String("borrow", "", "patch to borrow an instrument or effects from")
	part := flags.String("part", "", "voice or rack")
	preset := flags.String("preset", "", "preset ID")
	patch := flags.String("patch", "", "JSON patch or Sound desk ZIP")
	wav := flags.String("wav", "", "create a preview WAV")
	zip := flags.String("zip", "", "create a project ZIP")
	var placement production.Target
	flags.StringVar(&placement.Mode, "mode", "", "emit a session edit for new, voice or rack")
	flags.StringVar(&placement.Track, "track", "", "destination track")
	flags.StringVar(&placement.Prefix, "prefix", "", "local instrument and effect prefix")
	flags.BoolVar(&placement.DropParams, "dropparams", false, "remove reviewed incompatible settings on a voice change")
	flags.BoolVar(&placement.AcceptChanges, "acceptchanges", false, "accept reviewed changes to how notes play")
	flags.BoolVar(&placement.KeepPhrase, "keepphrase", false, "append the audition phrase to the session")
	flags.BoolVar(&placement.KeepMaster, "keepmaster", false, "append the Sound desk mastering chain after existing master inserts")
	sessionScore := flags.String("score", "", "destination score for revision-checked session edits")
	reference := flags.String("reference", "", "optional stereo reference for -check")
	check := flags.String("check", "", "measure a stereo WAV master")
	target := flags.Float64("target", -14, "target integrated loudness in LUFS")
	ceiling := flags.Float64("ceiling", -1, "true peak ceiling in dBTP")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("positional arguments are unsupported")
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	for name, value := range map[string]string{"preset": *preset, "patch": *patch, "wav": *wav, "zip": *zip, "check": *check, "reference": *reference, "mode": placement.Mode, "track": placement.Track, "prefix": placement.Prefix, "score": *sessionScore} {
		if set[name] && value == "" {
			return fmt.Errorf("-%s requires a value", name)
		}
	}
	if set["reference"] && !set["check"] {
		return fmt.Errorf("-reference requires -check")
	}
	if *share && (*list || set["check"]) {
		return fmt.Errorf("-share requires a preset or patch")
	}
	if set["borrow"] || set["part"] {
		if *borrow == "" || (*part != "voice" && *part != "rack") || *list || set["check"] {
			return fmt.Errorf("choose a base patch and use -borrow FILE with -part voice or -part rack")
		}
		if *patch == "-" && *borrow == "-" {
			return fmt.Errorf("choose only one patch from stdin")
		}
	}
	planning := set["mode"] || set["track"] || set["prefix"] || set["dropparams"] || set["acceptchanges"] || set["score"] || set["keepphrase"] || set["keepmaster"]
	if planning && (!set["mode"] || !set["track"] || set["list"] || set["wav"] || set["zip"] || set["check"]) {
		return fmt.Errorf("a session edit requires -mode and -track with one patch and no other output")
	}
	if (placement.KeepPhrase || placement.KeepMaster) && !set["score"] {
		return fmt.Errorf("-keepphrase and -keepmaster require -score FILE")
	}
	if set["score"] && *sessionScore == "-" {
		return fmt.Errorf("-score requires a destination file path")
	}
	r := response{Schema: schema, OK: true}
	if *list {
		if set["preset"] || set["patch"] || set["wav"] || set["zip"] || set["check"] || set["target"] || set["ceiling"] {
			return fmt.Errorf("-list cannot be combined with other options")
		}
		r.Inserts, r.MaxInserts = production.InsertChoices(), production.MaxInserts
		blank := production.Blank()
		r.Blank, r.Stages = &blank, production.StageSpecs
		r.Kind, r.Presets, r.Chains, r.Instruments = "list", append([]production.Patch{}, production.Presets...), production.Chains, production.Instruments
		r.Presets = append(r.Presets, production.Designs()...)
		r.Instruments = append(append([]string{}, r.Instruments...), "synth")
	} else if set["check"] {
		if set["preset"] || set["patch"] || set["wav"] || set["zip"] {
			return fmt.Errorf("-check cannot be combined with production options")
		}
		f, err := os.Open(*check)
		if err != nil {
			return err
		}
		defer f.Close()
		report, err := mastercheck.Analyze(context.Background(), f, *target, *ceiling)
		if err != nil {
			return err
		}
		r.Kind, r.Input, r.Master = "check", *check, &report
		if set["reference"] {
			ref, err := os.Open(*reference)
			if err != nil {
				return err
			}
			defer ref.Close()
			b, err := mastercheck.Analyze(context.Background(), ref, *target, *ceiling)
			if err != nil {
				return fmt.Errorf("reference: %w", err)
			}
			comparison := mastercheck.Compare(report, b)
			r.ReferenceInput, r.Reference, r.Comparison = *reference, &b, &comparison
		}
	} else {
		if set["target"] || set["ceiling"] {
			return fmt.Errorf("-target and -ceiling require -check")
		}
		if set["preset"] == set["patch"] {
			return fmt.Errorf("choose exactly one of -preset or -patch")
		}
		if set["wav"] && set["zip"] {
			return fmt.Errorf("choose at most one of -wav or -zip")
		}
		var p production.Patch
		if *preset == "blank" {
			p = production.Blank()
		} else if set["preset"] {
			found := false
			for _, candidate := range append(production.Designs(), production.Presets...) {
				if candidate.ID == *preset {
					p, found = candidate, true
					break
				}
			}
			if !found {
				return fmt.Errorf("unknown preset %q", *preset)
			}
		} else {
			var err error
			p, err = readPatch(*patch)
			if err != nil {
				return err
			}
		}
		if err := production.Validate(p); err != nil {
			return err
		}
		if *borrow != "" {
			donor, err := readPatch(*borrow)
			if err != nil {
				return fmt.Errorf("borrow: %w", err)
			}
			p, err = production.Remix(p, donor, *part)
			if err != nil {
				return err
			}
		}
		score, err := production.Score(p)
		if err != nil {
			return err
		}
		r.Kind, r.Patch, r.Score = "patch", &p, score
		if *share {
			r.Code, err = production.ShareCode(p)
			if err != nil {
				return err
			}
		}
		if planning {
			var revision, sourceRevision string
			if set["score"] {
				data, err := os.ReadFile(*sessionScore)
				if err != nil {
					return fmt.Errorf("score: %w", err)
				}
				absolute, err := filepath.Abs(*sessionScore)
				if err != nil {
					return fmt.Errorf("score: %w", err)
				}
				sources, err := project.ReadSources(*sessionScore, map[string][]byte{absolute: data})
				if err != nil {
					return fmt.Errorf("score: %w", err)
				}
				score, diagnostics := sources.Parse()
				for _, d := range diagnostics {
					if d.Severity == "error" {
						return fmt.Errorf("score: %s", d.Text())
					}
				}
				p, diagnostics := project.FromScore(score)
				if p == nil {
					return fmt.Errorf("score: %v", diagnostics)
				}
				placement.SetSessionProject(p)
				revision, sourceRevision = edit.Revision(data), sources.ScoreRevision()
			}
			env, err := production.SessionEdit(p, placement)
			if err != nil {
				return err
			}
			env.Revision, env.SourceRevision = revision, sourceRevision
			r.Kind, r.Edit = "edit", &env
		}
		if set["wav"] || set["zip"] {
			var data []byte
			var path string
			if set["wav"] {
				path = *wav
				data, err = production.WAV(p)
			} else {
				path = *zip
				data, err = production.ZIP(p)
			}
			if err != nil {
				return err
			}
			r.Artifact, err = createArtifact(path, data)
			if err != nil {
				return err
			}
		}
	}
	return json.NewEncoder(output).Encode(r)
}

func readPatch(path string) (production.Patch, error) {
	if path == "-" {
		return production.ReadPatch(os.Stdin)
	}
	var p production.Patch
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	return production.ReadPatch(f)
}

func createArtifact(path string, data []byte) (*artifact, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return nil, err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		if writeErr != nil {
			return nil, writeErr
		}
		return nil, closeErr
	}
	hash := sha256.Sum256(data)
	return &artifact{Path: path, SHA256: hex.EncodeToString(hash[:]), Bytes: len(data)}, nil
}
