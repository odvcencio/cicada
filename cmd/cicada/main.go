// Command cicada provides the first grammar-backed language tools.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/instrument"
	"m31labs.dev/cicada/internal/delivery"
	"m31labs.dev/cicada/internal/filetarget"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/kernel/seq"
	"m31labs.dev/cicada/lsp"
	"m31labs.dev/cicada/notation"
	"m31labs.dev/cicada/project"
	"m31labs.dev/cicada/render"
)

func main() {
	beginRunLog(os.Args)
	defer finishMain()
	// Extract --cpuprofile without opening its destination: the command's
	// own paths are validated against it below, before any file is created,
	// so a mistyped destination can never truncate a score.
	args, cpuprofilePath, err := extractCPUProfileFlag(os.Args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cicada:", err)
		exitProcess(2)
	}
	rest, timingWanted := takeTimingFlag(args)
	os.Args = rest
	defer func() { stopCPUProfile() }()
	if len(os.Args) > 1 && os.Args[1] == "render" {
		armInterruptCleanup()
	}
	if handled, exitCode := handleCLIHelp(os.Args[1:], os.Stdout, os.Stderr); handled {
		if exitCode != 0 {
			exitProcess(exitCode)
		}
		return
	}
	if cpuprofilePath != "" {
		if err := validateCPUProfileDestination(cpuprofilePath, cpuProfileCandidates(os.Args)); err != nil {
			fmt.Fprintln(os.Stderr, "cicada:", err)
			exitProcess(2)
		}
		if err := startCPUProfile(cpuprofilePath); err != nil {
			fmt.Fprintln(os.Stderr, "cicada:", err)
			exitProcess(2)
		}
	}
	if timingWanted {
		startTiming()
	}
	if len(os.Args) > 1 && os.Args[1] == "transcribe" {
		if err := transcribeCommand(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "wam2" {
		if err := wam2Command(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "director" {
		if err := directorCommand(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "game-score" {
		if err := gameScoreCommand(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "compare-set" {
		if code := runCompareSet(os.Args[2:]); code != 0 {
			exitProcess(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "plugin" {
		if code := pluginCommand(os.Args[2:], os.Stdout, os.Stderr); code != 0 {
			exitProcess(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "fit-model" {
		if err := fitModelCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "record-pack" {
		if err := recordPackCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "record-kit" {
		if err := recordKitCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "lib" {
		if err := libCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "studio" {
		if err := studioCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "lsp" {
		if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: cicada lsp")
			exitProcess(2)
		}
		if err := lsp.Serve(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "save-as" {
		if err := saveAsCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "bundle" {
		if err := bundleCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "new" {
		if err := newCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "fix" {
		if err := fixCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "apply" {
		if err := applyCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "diagnostics" {
		if err := diagnosticsCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "intents" {
		if err := intentsCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if code := mcpCommand(os.Args[2:], os.Stdin, os.Stdout, os.Stderr); code != 0 {
			exitProcess(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "song" {
		if err := songCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "agents" {
		if code := agentsCommand(os.Args[2:], os.Stdout, os.Stderr); code != 0 {
			exitProcess(code)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "check" {
		if err := checkCommand(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "play" {
		if err := playCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "fields" {
		data, err := project.FieldsJSON()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		fmt.Println(string(data))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "params" {
		if err := paramsCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			var coded *paramsError
			if errors.As(err, &coded) && coded.code == "usage" {
				exitProcess(2)
			}
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "view" {
		if err := viewCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "explain" {
		if err := explainCommand(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			var coded *explainError
			if errors.As(err, &coded) && coded.code == "usage" {
				exitProcess(2)
			}
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "gen" {
		if err := generatorCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "convert" || os.Args[1] == "compare") {
		projectCommand(os.Args[1:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "fmt" {
		formatCommand(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "highlight" {
		highlightCommand(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "symbols" {
		symbolsCommand(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "measure" {
		exitProcess(measureCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "styles" {
		exitProcess(stylesCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "log" {
		exitProcess(logCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "theory" {
		exitProcess(theoryCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "prove" {
		exitProcess(proveCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "asset" {
		exitProcess(assetCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "clip" {
		exitProcess(clipCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && (os.Args[1] == "version" || isVersionFlag(os.Args[1])) {
		exitProcess(versionCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "verify-wav" {
		verifyWAVCommand(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "audition" {
		if err := auditionCommand(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "verify-stems" {
		verifyStemsCommand(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "verify-midi" {
		if err := verifyMIDICommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "compare-midi" {
		if err := compareMIDICommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "import-midi" {
		if err := importMIDICommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "golden" {
		if err := goldenCommand(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "render" || os.Args[1] == "stems") && hasJSONFlag(os.Args[2:]) {
		exitProcess(renderJSONMain(os.Args[1], os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) < 3 || (os.Args[1] != "render" && os.Args[1] != "stems" && os.Args[1] != "midi" && len(os.Args) > 5) {
		usage()
	}
	command := os.Args[1]
	if (command == "validate" || command == "ast") && len(os.Args) != 3 {
		usage()
	}
	if command == "events" && len(os.Args) != 5 {
		usage()
	}
	if command == "graph" && len(os.Args) != 4 {
		usage()
	}
	var renderPath string
	var renderOptions render.Options
	var renderTarget *renderTargetOptions
	var renderRequest deliveryRequest
	var midiOpts midiOptions
	if command == "render" || command == "stems" {
		wantBits := 24
		if command == "stems" {
			wantBits = 32
		}
		renderPath, renderOptions, renderTarget, renderRequest = renderArgsDelivery(os.Args[3:], wantBits)
	} else if command == "midi" {
		midiOpts = parseMIDIArgs(os.Args[3:])
	}
	if command != "validate" && command != "ast" && command != "events" && command != "graph" && command != "render" && command != "stems" && command != "midi" {
		usage()
	}
	path := os.Args[2]
	inspection, err := inspectScore(path)
	if err != nil {
		if command == "render" || command == "stems" {
			recordErrorCode("unreadable_score")
		}
		fmt.Fprintln(os.Stderr, err)
		exitProcess(1)
	}
	score, semantic, diagnostics := inspection.score, inspection.semantic, inspection.diagnostics
	// Audio assets and sampler packs resolve from the project folder, where
	// check looks, not from the folder of the score that was named.
	renderOptions.AssetDir = inspection.root(path)
	if renderTarget != nil && renderTarget.ExportName != "" {
		if err := applyExportTarget(semantic, &renderOptions, renderTarget); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
	}
	var programs map[string]*instrument.Program
	if command == "graph" && !hasDiagnosticErrors(diagnostics) {
		programs, _ = project.Check(score)
	}
	hasErrors := false
	for _, d := range diagnostics {
		if d.Position.File == "" {
			d.Position.File = path
		}
		fmt.Fprintln(os.Stderr, d.Error())
		if d.Severity == "error" {
			hasErrors = true
		}
	}
	if hasErrors {
		if command == "render" || command == "stems" {
			recordErrorCode("invalid_score")
		}
		exitProcess(1)
	}
	switch command {
	case "validate":
		fmt.Println(path)
	case "ast":
		writeJSON(score)
	case "events":
		if err := emitEvents(score, os.Args[3], os.Args[4]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
	case "graph":
		program := programs[os.Args[3]]
		if program == nil {
			fmt.Fprintln(os.Stderr, "unknown instrument", os.Args[3])
			exitProcess(1)
		}
		writeJSON(program)
	case "render":
		renderOptions.AssetRoot = inspection.root(path)
		renderOptions.AssetDir = inspection.root(path)
		err := renderFileDelivery(score, renderPath, renderOptions, renderTarget, renderRequest)
		recordRenderText(command, err)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
	case "stems":
		renderOptions.AssetRoot = inspection.root(path)
		renderOptions.AssetDir = inspection.root(path)
		report, _, err := renderStemsDelivered(score, renderOptions, renderTarget, renderPath)
		recordRenderText(command, err)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		count := len(score.Tracks) + 5
		if len(renderOptions.StemTracks) > 0 {
			count = len(renderOptions.StemTracks) + 1
		}
		recordLanes(report.LaneReport, report.LaneTimings)
		fmt.Printf("%s: %d stems, %d bars from bar %d, %d frames at %d Hz, %s\n", renderPath, count, report.Bars, report.From+1, report.Frames, report.SampleRate, laneSummary(report.LaneReport))
		warnNormalizeSkipped(os.Stderr, report)
	case "midi":
		midiOpts.libraryAliases = score.LibraryAliases
		if err := midiFile(semantic, midiOpts); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
	}
}

func verifyStemsCommand(args []string) {
	if len(args) < 1 {
		usage()
	}
	flags := flag.NewFlagSet("verify-stems", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	tap := flags.String("tap", "pre-comp", "tap to verify")
	residual := flags.Float64("residual-max-db", -80, "maximum bus sum residual in dBFS")
	if err := flags.Parse(args[1:]); err != nil || len(flags.Args()) != 0 || *tap != "pre-comp" {
		usage()
	}
	report, err := render.VerifyStems(nil, args[0], render.VerifyStemsOptions{ResidualMaxDB: *residual})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitProcess(1)
	}
	fmt.Printf("%s: %d float32 stems, %d frames, pre-comp residual %.2f dBFS\n", args[0], report.Files, report.Frames, report.ResidualPeakDB)
}

func hasDiagnosticErrors(diagnostics []notation.Diagnostic) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == "error" {
			return true
		}
	}
	return false
}

func appendUniqueDiagnostics(existing, extra []notation.Diagnostic) []notation.Diagnostic {
	seen := make(map[notation.Diagnostic]bool, len(existing)+len(extra))
	for _, diagnostic := range existing {
		seen[diagnostic] = true
	}
	for _, diagnostic := range extra {
		if !seen[diagnostic] {
			existing = append(existing, diagnostic)
			seen[diagnostic] = true
		}
	}
	return existing
}

// isVersionFlag reports whether arg is --version or -version, which run the
// version command.
func isVersionFlag(arg string) bool { return arg == "--version" || arg == "-version" }

// usage prints the usage of the command being run, as cicada help shows it,
// or every command when there is none, and exits with status 2.
func usage() {
	if len(os.Args) > 1 {
		if entry, ok := findCommandHelp(os.Args[1]); ok {
			fmt.Fprintln(os.Stderr, "usage: "+entry.usage)
			fmt.Fprintln(os.Stderr, "run cicada help "+entry.name+" for its flags")
			exitProcess(2)
		}
	}
	fmt.Fprintln(os.Stderr, "usage: cicada <command> [arguments]")
	fmt.Fprintln(os.Stderr, "commands:")
	for _, entry := range commandHelpEntries {
		fmt.Fprintln(os.Stderr, "  "+entry.usage)
	}
	fmt.Fprintln(os.Stderr, "run cicada help <command> for its flags")
	exitProcess(2)
}

func formatCommand(args []string) {
	if len(args) == 0 || len(args) == 1 && (args[0] == "--check" || args[0] == "-w") {
		check := len(args) == 1 && args[0] == "--check"
		if err := formatProjectCommand(check, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
		return
	}
	mode := "stdout"
	if len(args) == 2 {
		if args[0] == "--check" || args[0] == "-w" {
			mode, args = args[0], args[1:]
		} else {
			mode, args = args[1], args[:1]
		}
	}
	if len(args) != 1 || (mode != "stdout" && mode != "--check" && mode != "-w") {
		usage()
	}
	path := args[0]
	source, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitProcess(1)
	}
	var formatted []byte
	if filepath.Ext(path) == ".json" {
		var p *project.Project
		p, err = project.DecodeJSON(source)
		if err == nil {
			formatted, err = project.CanonicalJSON(p)
		}
	} else if filepath.Ext(path) == ".cicada" {
		var document *notation.Document
		document, err = notation.ParseDocument(source)
		if err == nil {
			formatted, err = notation.Format(document)
		}
		if err == nil && !bytes.Equal(source, formatted) {
			err = checkFormattedEquivalent(path, map[string][]byte{path: formatted})
		}
	} else {
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitProcess(1)
	}
	switch mode {
	case "--check":
		if !bytes.Equal(source, formatted) {
			fmt.Fprintln(os.Stderr, "--- "+path)
			fmt.Fprintln(os.Stderr, "+++ "+path+" (formatted)")
			fmt.Fprint(os.Stderr, simpleDiff(source, formatted))
			exitProcess(1)
		}
	case "-w":
		if !bytes.Equal(source, formatted) {
			if err := writeAtomic(path, formatted); err != nil {
				fmt.Fprintln(os.Stderr, err)
				exitProcess(1)
			}
		}
	default:
		if _, err := os.Stdout.Write(formatted); err != nil {
			fmt.Fprintln(os.Stderr, err)
			exitProcess(1)
		}
	}
}

func simpleDiff(before, after []byte) string {
	oldLines := bytes.Split(bytes.TrimSuffix(before, []byte("\n")), []byte("\n"))
	newLines := bytes.Split(bytes.TrimSuffix(after, []byte("\n")), []byte("\n"))
	var out bytes.Buffer
	fmt.Fprintf(&out, "@@ -1,%d +1,%d @@\n", len(oldLines), len(newLines))
	for _, line := range oldLines {
		fmt.Fprintf(&out, "-%s\n", line)
	}
	for _, line := range newLines {
		fmt.Fprintf(&out, "+%s\n", line)
	}
	return out.String()
}

func writeAtomic(path string, data []byte) error {
	target, err := filetarget.Resolve(path, filetarget.Existing)
	if err != nil {
		return err
	}
	path = target.Physical
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".cicada-format-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if err := temporary.Chmod(info.Mode().Perm()); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

type renderTargetOptions struct {
	LoudnessTarget        float64
	TruePeakMaxDBTP       float64
	Tolerance             float64
	MaxLimiterReductionDB float64
	MaxInputGainDB        float64
	Loudness              bool
	// TruePeakOnly asks for the true-peak ceiling alone: --true-peak-max
	// without --loudness, or an export block with true_peak and no loudness.
	TruePeakOnly         bool
	ExportName           string
	ExplicitRate         bool
	ExplicitBits         bool
	ExplicitTail         bool
	ExplicitNormalize    bool
	ExplicitLoudness     bool
	ExplicitTruePeak     bool
	ExplicitTolerance    bool
	ExplicitMaxInputGain bool
	// Stems marks the options of cicada stems: an export block's bit depth
	// does not change the stems' sample format, which --bits chooses.
	Stems bool
	// FLACOutput marks a render whose output name is .flac, which holds
	// 16 or 24 bit samples only.
	FLACOutput bool
}

func (t renderTargetOptions) maxLimiterReductionDB() float64 {
	if t.MaxLimiterReductionDB > 0 {
		return t.MaxLimiterReductionDB
	}
	return maxExportLimiterReductionDB
}

func (t renderTargetOptions) maxInputGainDB() float64 {
	if t.ExplicitMaxInputGain || t.MaxInputGainDB > 0 {
		return t.MaxInputGainDB
	}
	return maxExportInputGainDB
}

func applyExportTarget(p *project.Project, opts *render.Options, target *renderTargetOptions) error {
	if p == nil || opts == nil || target == nil {
		return fmt.Errorf("export settings need a compiled project")
	}
	var selected *project.Export
	for i := range p.Exports {
		if p.Exports[i].ID == target.ExportName {
			selected = &p.Exports[i]
			break
		}
	}
	var preset *delivery.Preset
	if selected == nil {
		// A score that declares no export of this name falls back to the
		// built-in preset of that name; a declared export always wins.
		var ok bool
		selected, preset, ok = builtinExport(target.ExportName)
		if !ok {
			return fmt.Errorf("unknown export %s; the score declares no such export and the built-in presets are %s", target.ExportName, builtinExportNames())
		}
	}
	if selected.Rate != nil && !target.ExplicitRate {
		opts.SampleRate = *selected.Rate
	}
	if selected.Bits != nil && !target.ExplicitBits && !target.Stems {
		opts.Bits = *selected.Bits
		if opts.Bits == 32 && target.FLACOutput {
			return fmt.Errorf("export %s sets bits = 32, which a .flac output cannot hold: FLAC holds 16 or 24 bit samples; pass --bits 16 or --bits 24, or write a .wav file", selected.ID)
		}
	}
	if selected.Tail != nil && selected.Tail.Number != nil && !target.ExplicitTail {
		opts.TailSec = *selected.Tail.Number / 1000
	}
	if selected.Normalize != nil && !target.ExplicitNormalize {
		opts.Normalize = *selected.Normalize
	}
	if selected.Loudness != nil && selected.Loudness.Number != nil && !target.ExplicitLoudness {
		target.LoudnessTarget = *selected.Loudness.Number
		target.Loudness = true
	}
	if selected.TruePeak != nil && selected.TruePeak.Number != nil && !target.ExplicitTruePeak {
		target.TruePeakMaxDBTP = *selected.TruePeak.Number
	}
	if target.Loudness {
		target.TruePeakOnly = false
		// The tolerance resolves like every other option: an explicit value
		// (including 0) wins, then the preset's, then the default. A score
		// export has no preset behind it, so it resolves to the default.
		var explicit *float64
		if target.ExplicitTolerance {
			v := target.Tolerance
			explicit = &v
		}
		target.Tolerance = delivery.ResolveToleranceLU(explicit, preset)
	}
	if !target.Loudness && selected.TruePeak != nil && selected.TruePeak.Number != nil {
		target.TruePeakOnly = true
	}
	if target.Loudness && opts.Normalize {
		return fmt.Errorf("CICADA-UNSUPPORTED: export %s cannot combine loudness targeting and normalize", selected.ID)
	}
	if target.TruePeakOnly && opts.Normalize {
		return fmt.Errorf("CICADA-UNSUPPORTED: export %s cannot combine a true-peak ceiling and normalize", selected.ID)
	}
	return nil
}

const loudnessPassLimit = 6

// loudnessRenderPass renders one measurement pass; tests replace it to inject
// DC offsets the fixtures do not produce.
var loudnessRenderPass = render.WAV

// newLoudnessMasterCache creates the temporary file that lets later passes
// replay the first pass's mix; tests replace it to fail the way a full disk does.
var newLoudnessMasterCache = render.NewMasterCache

// loudnessPassFile is the candidate WAV that one pass writes.
type loudnessPassFile interface {
	io.Writer
	Sync() error
	Close() error
}

// openLoudnessPassFile opens and empties the candidate file for one pass; tests
// wrap the file to fail its sync or close the way a full disk does.
var openLoudnessPassFile = func(path string) (loudnessPassFile, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return nil, err
	}
	return file, nil
}

// copyLoudnessFile copies a pass's WAV over the file that keeps the best render
// so far; tests replace it to fail the way a full disk does.
var copyLoudnessFile = copyRenderFile

// When the score's master chain holds a limiter, loudness targeting applies its
// gain as makeup gain into the chain's last limiter, after every insert ahead
// of it (which runs as in playback), and lets that limiter hold the true-peak
// ceiling. Two guard rails keep the search from crushing the mix:
//   - the gain never exceeds +12 dB, which already covers the 2 to 3 LU gaps
//     seen on punchy mixes with room to spare; all of it reaches the limiter;
//   - the last limiter's gain reduction stays at or below 6 dB, the upper end
//     of ordinary streaming-master practice (a few dB of limiting). A limiter
//     ahead of it does not count: it runs as in playback, whatever the gain.
//
// A target that needs more is reported as a shortfall, not forced.
//
// Without a limiter the gain stops at the true-peak ceiling, and never exceeds
// maxExportGainDB, the most the renderer takes as an export gain.
const (
	maxExportInputGainDB        = 12.0
	maxExportLimiterReductionDB = 6.0
	maxExportGainDB             = 24.0
)

func renderFile(score *notation.Score, path string, opts render.Options, target *renderTargetOptions) error {
	return renderFileDelivery(score, path, opts, target, deliveryRequest{})
}

// renderFileDelivery is renderFile with the delivery format and metadata of
// request: a .flac name, or --meta values. The render goes through the
// unchanged pipeline into a temporary WAV beside path, which becomes path only
// when the whole delivery succeeds (see deliveryPlan).
func renderFileDelivery(score *notation.Score, path string, opts render.Options, target *renderTargetOptions, request deliveryRequest) error {
	if err := ensureOutputFolder(path); err != nil {
		return err
	}
	plan, err := newDeliveryPlan(path, request)
	if err != nil {
		return err
	}
	defer plan.cleanup()
	if err := renderFileTo(score, plan.work, path, opts, target); err != nil {
		// After a loudness shortfall the search keeps its best pass, and a
		// plain .wav render writes it as the output. A .flac or --meta render
		// does the same: the best pass is encoded or tagged and delivered,
		// and the shortfall still fails the command.
		var shortfall *loudnessShortfallError
		if plan.active && errors.As(err, &shortfall) && !shortfall.noFile {
			if _, finishErr := plan.finish(); finishErr != nil {
				// Both failures are reported: the returned error carries
				// the shortfall and the delivery failure, and the caller
				// prints it, so neither replaces the other.
				return &shortfallDeliveryError{shortfall: err, delivery: finishErr}
			}
		}
		return err
	}
	if _, err := plan.finish(); err != nil {
		return err
	}
	return nil
}

// renderFileTo renders into work and reports it under the name label.
func renderFileTo(score *notation.Score, work, label string, opts render.Options, target *renderTargetOptions) error {
	if target != nil && target.Loudness {
		return renderLoudnessFileAs(score, work, label, opts, *target)
	}
	path := work
	var report render.Report
	var measurement *render.VerifyReport
	suffix := ""
	var lanes render.LaneReport
	var timings render.LaneTimings
	if target != nil && target.TruePeakOnly {
		result, err := renderTruePeakFile(score, path, opts, *target)
		if err != nil {
			return err
		}
		report, measurement = result.render, &result.measurement
		lanes, timings = result.firstLanes, result.firstTimings
		suffix = fmt.Sprintf(", true-peak ceiling %s dBTP met with applied gain %+.2f dB in %d passes", formatDBTP(target.TruePeakMaxDBTP), result.AppliedGainDB, result.Passes)
	} else {
		var err error
		report, err = renderPlainFile(score, path, opts)
		if err != nil {
			return err
		}
		measurement = measureRender(path, report, opts, os.Stderr)
		lanes, timings = report.LaneReport, report.LaneTimings
	}
	path = label
	recordLanes(lanes, timings)
	fmt.Printf("%s: %d bars from bar %d, %d frames at %d Hz, pre-limiter peak %.3f, pre-limiter overs %d, output peak %.3f, ceiling samples %d, clipped samples %d%s, %s\n", path, report.Bars, report.From+1, report.Frames, report.SampleRate, report.Peak, report.PreLimiterOvers, report.OutputPeak, report.CeilingSamples, report.ClippedSamples, measurementSummary(measurement)+suffix, laneSummary(report.LaneReport))
	warnNormalizeSkipped(os.Stderr, report)
	for _, w := range renderWarnings(report.PreLimiterOvers, measurement) {
		fmt.Fprintln(os.Stderr, "warning: "+w.Message)
	}
	return nil
}

// measureRender measures the WAV that a plain render wrote: integrated
// loudness, true peak and loudness range. A file that cannot be measured is
// not a failed render, so the error is a warning and the result is nil.
func measureRender(path string, report render.Report, opts render.Options, warning io.Writer) *render.VerifyReport {
	endMeasure := stagetime.Start("render.measure")
	measurement, err := render.MeasureRenderedWAV(path, report.SampleRate, opts.Bits)
	endMeasure()
	if err != nil {
		fmt.Fprintf(warning, "warning: could not measure %s: %v\n", path, err)
		return nil
	}
	return &measurement
}

// measurementSummary is the text a render line adds for its measurement.
func measurementSummary(m *render.VerifyReport) string {
	if m == nil {
		return ""
	}
	return fmt.Sprintf(", integrated %s LUFS, true peak %s dBTP", formatDB(m.IntegratedLUFS), formatDB(m.TruePeakDBTP))
}

// warnNormalizeSkipped prints a warning when --normalize was skipped because
// the range is silent (render.Report.NormalizeSkipped).
func warnNormalizeSkipped(w io.Writer, report render.Report) {
	if report.NormalizeSkipped != "" {
		fmt.Fprintln(w, "warning: "+report.NormalizeSkipped)
	}
}

// newNormalizeMasterCache creates the temporary file that lets the second
// render of peak normalization replay the first one's mix; tests replace it.
var newNormalizeMasterCache = render.NewMasterCache

// renderPlainFile renders a score without a loudness target into path,
// through a temporary file that replaces path only when the render succeeds.
//
// Peak normalization renders the song twice: once to measure the output peak
// and once more with the gain that puts that peak at -1 dBFS. The second
// render differs from the first only in that output gain, which enters after
// the mix, so it replays the first render's stored mix (render.MasterCache)
// and writes the same bytes. The cache only saves time: when its file cannot
// be created the render runs in full, and when the render fails while the
// cache exists (the cache took the disk space the output needed, or could not
// be read back) the cache is removed and the render runs once more without it.
// Any other failure is returned as it is. CICADA_RENDER_NO_REUSE=1 renders
// both times in full.
func renderPlainFile(score *notation.Score, path string, opts render.Options) (render.Report, error) {
	removeStaleRenderFiles(filepath.Dir(path))
	if !opts.Normalize || opts.MasterCache != nil || !renderReuseAllowed() {
		return renderPlainFileAttempt(score, path, opts)
	}
	cache, err := newNormalizeMasterCache(filepath.Dir(path))
	if err != nil {
		return renderPlainFileAttempt(score, path, opts)
	}
	cached := opts
	cached.MasterCache = cache
	report, err := renderPlainFileAttempt(score, path, cached)
	// Close empties the file before it removes it, so the space comes back
	// even when the removal fails; there is nothing more to do with its error.
	cache.Close()
	if err == nil || !masterCacheFault(err) {
		return report, err
	}
	return renderPlainFileAttempt(score, path, opts)
}

// renderPlainFileAttempt renders into path once; tests replace it to count
// the attempts.
var renderPlainFileAttempt = renderPlainFileOnce

// masterCacheFault reports whether a render failed because of its stored mix:
// the mix could not be read back, or the disk ran out of the space that the
// cache file takes.
func masterCacheFault(err error) bool {
	return errors.Is(err, render.ErrMasterCacheRead) || isNoSpace(err)
}

func renderPlainFileOnce(score *notation.Score, path string, opts render.Options) (render.Report, error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".cicada-render-*")
	if err != nil {
		return render.Report{}, err
	}
	defer os.Remove(file.Name())
	defer removeOnInterrupt(file.Name())()
	if info, err := os.Stat(path); err == nil {
		if err := file.Chmod(info.Mode().Perm()); err != nil {
			file.Close()
			return render.Report{}, err
		}
	} else if !os.IsNotExist(err) {
		file.Close()
		return render.Report{}, err
	} else if err := file.Chmod(renderedFileMode); err != nil {
		// A new file is readable by everyone, as stems are, not 0600 as the
		// temporary file is.
		file.Close()
		return render.Report{}, err
	}
	endSynthesize := stagetime.Start("render.synthesize")
	report, renderErr := render.WAV(score, opts, file)
	endSynthesize()
	if renderErr == nil {
		renderErr = file.Sync()
	}
	closeErr := file.Close()
	if renderErr != nil {
		return render.Report{}, renderErr
	}
	if closeErr != nil {
		return render.Report{}, closeErr
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return render.Report{}, err
	}
	return report, nil
}

// renderedFileMode is the mode of a rendered WAV that did not exist before.
const renderedFileMode os.FileMode = 0o644

// truePeakPassLimit is the most passes a true-peak-only render makes: the
// first at unity gain, and up to three that cut the gain.
const truePeakPassLimit = 4

// truePeakFileReport is the result of a true-peak-only render (--true-peak-max
// without --loudness, or an export block with true_peak and no loudness).
type truePeakFileReport struct {
	MaxDBTP       float64
	MeasuredDBTP  float64
	AppliedGainDB float64
	Passes        int
	Met           bool
	render        render.Report
	measurement   render.VerifyReport
	// firstLanes and firstTimings are how the first synthesis used its lanes
	// and what that cost. A later pass may replay the first one's mix and
	// then has no lanes of its own.
	firstLanes   render.LaneReport
	firstTimings render.LaneTimings
}

// renderTruePeakFile renders a score so that its true peak is at or under the
// ceiling. Pass 1 renders at unity gain, as a plain render does; when its true
// peak is within the ceiling that file is kept, byte for byte. Otherwise the
// gain is cut by noLimiterCutDB and the song rendered again, at most
// truePeakPassLimit passes in all and never with a positive gain. The file
// replaces path only when the ceiling is met; when it is not, the error is a
// renderFailure with the reason true_peak_over_ceiling and no file is written.
func renderTruePeakFile(score *notation.Score, path string, opts render.Options, target renderTargetOptions) (truePeakFileReport, error) {
	result := truePeakFileReport{MaxDBTP: target.TruePeakMaxDBTP}
	dir := filepath.Dir(path)
	removeStaleRenderFiles(dir)
	candidate, err := os.CreateTemp(dir, ".cicada-loudness-candidate-*")
	if err != nil {
		return result, err
	}
	candidatePath := candidate.Name()
	defer os.Remove(candidatePath)
	defer removeOnInterrupt(candidatePath)()
	if err := candidate.Close(); err != nil {
		return result, err
	}
	var masterCache *render.MasterCache
	if renderReuseAllowed() {
		if cache, cacheErr := newLoudnessMasterCache(dir); cacheErr == nil {
			masterCache = cache
			defer func() {
				if masterCache != nil {
					masterCache.Close()
				}
			}()
		}
	}
	limiterMode := false
	if p, _ := project.FromScore(score); p != nil {
		limiterMode = project.MasterHasLimiter(p)
	}
	gain := 0.0
	for pass := 1; pass <= truePeakPassLimit; pass++ {
		passOptions := opts
		passOptions.MasterGainDB = gain
		passOptions.Normalize = false
		passOptions.MasterCache = masterCache
		replaysBefore := masterCache.Replays()
		passStart := time.Now()
		passReport, err := renderLoudnessPass(score, passOptions, candidatePath)
		replayed := err == nil && masterCache.Replays() > replaysBefore
		if err != nil && masterCache != nil {
			masterCache.Close()
			masterCache = nil
			passOptions.MasterCache = nil
			passReport, err = renderLoudnessPass(score, passOptions, candidatePath)
			replayed = false
		}
		if err != nil {
			return result, err
		}
		recordPassSpan(pass, replayed, passStart)
		endMeasure := startPassSpan(pass, "measure")
		measurement, err := render.MeasureRenderedWAV(candidatePath, passReport.SampleRate, opts.Bits)
		endMeasure()
		if err != nil {
			return result, err
		}
		result.Passes, result.AppliedGainDB, result.render, result.measurement = pass, gain, passReport, measurement
		if !replayed && result.firstTimings.Empty() {
			result.firstLanes, result.firstTimings = passReport.LaneReport, passReport.LaneTimings
		}
		result.MeasuredDBTP = measurement.TruePeakDBTP
		if !(measurement.TruePeakDBTP > target.TruePeakMaxDBTP) {
			result.Met = true
			break
		}
		var cut float64
		if limiterMode {
			// A master limiter holds the peak itself; the gain goes in ahead of it.
			cut = measurement.TruePeakDBTP - target.TruePeakMaxDBTP + 0.05
		} else {
			cut = noLimiterCutDB(passReport.Peak, measurement.TruePeakDBTP, target.TruePeakMaxDBTP, math.NaN())
		}
		next := math.Max(-120, gain-cut)
		if next >= gain {
			break
		}
		gain = next
	}
	if !result.Met {
		return result, &renderFailure{reason: "true_peak_over_ceiling", message: fmt.Sprintf("true peak %.2f dBTP exceeds ceiling %s dBTP after %d passes, the last at %+.2f dB; no file was written", result.MeasuredDBTP, formatDBTP(target.TruePeakMaxDBTP), result.Passes, result.AppliedGainDB)}
	}
	if info, err := os.Stat(path); err == nil {
		err = os.Chmod(candidatePath, info.Mode().Perm())
		if err != nil {
			return result, err
		}
	} else if !os.IsNotExist(err) {
		return result, err
	} else if err := os.Chmod(candidatePath, renderedFileMode); err != nil {
		return result, err
	}
	if err := os.Rename(candidatePath, path); err != nil {
		return result, err
	}
	return result, nil
}

func renderLoudnessFile(score *notation.Score, path string, opts render.Options, target renderTargetOptions) error {
	return renderLoudnessFileAs(score, path, path, opts, target)
}

// renderLoudnessFileAs renders the loudness search's file into work and
// prints its lines under the name label.
func renderLoudnessFileAs(score *notation.Score, work, path string, opts render.Options, target renderTargetOptions) error {
	report, err := renderLoudnessFileReport(score, work, opts, target, nil)
	var shortfall *loudnessShortfallError
	noFile := errors.As(err, &shortfall) && shortfall.noFile
	if report.Passes > 0 {
		if !noFile {
			recordLanes(report.Lanes, report.LaneTimings)
			fmt.Printf("%s: %d bars from bar %d, %d frames at %d Hz, achieved %.2f LUFS, true peak %.2f dBTP, applied gain %+.2f dB, DC correction L %+.7f/R %+.7f FS, passes %d (full syntheses %d, cached replays %d, repeats %d), largest limiter gain reduction %.2f dB, %s\n",
				path, report.Bars, report.From+1, report.Frames, report.SampleRate, report.AchievedLUFS, report.TruePeakDBTP, report.AppliedGainDB, report.DCCorrection.LeftFS, report.DCCorrection.RightFS, report.Passes, report.Syntheses, report.Replays, report.Repeats, report.LargestLimiterReductionDB, laneSummary(report.Lanes))
		}
		for i, pass := range report.PassLog {
			fmt.Printf("%s: pass %d: %s\n", path, i+1, pass)
		}
		for _, note := range report.Notes {
			fmt.Printf("%s: note: %s\n", path, note)
		}
		if report.limiterMode && !noFile {
			maxLimiter := report.maxLimiterReductionDB
			if maxLimiter == 0 {
				maxLimiter = maxExportLimiterReductionDB
			}
			maxInputGain := report.maxInputGainDB
			if !report.hasMaxInputGain {
				maxInputGain = maxExportInputGainDB
			}
			fmt.Printf("%s: gain applied ahead of the score's last master limiter, after the master inserts before it, which run as in playback; master limiter gain reduction %.2f dB (maximum %.1f dB), gain cap +%s dB\n",
				path, report.MasterLimiterReductionDB, maxLimiter, strconv.FormatFloat(maxInputGain, 'f', -1, 64))
		}
		if err == nil || (shortfall != nil && !noFile) {
			var m *render.VerifyReport
			if !math.IsNaN(report.TruePeakDBTP) {
				m = &render.VerifyReport{TruePeakDBTP: report.TruePeakDBTP}
			}
			for _, w := range renderWarnings(report.PreLimiterOvers, m) {
				fmt.Fprintln(os.Stderr, "warning: "+w.Message)
			}
		}
	}
	return err
}

type loudnessFileReport struct {
	TargetLUFS     float64 `json:"target_lufs"`
	AchievedLUFS   float64 `json:"achieved_lufs"`
	TruePeakDBTP   float64 `json:"true_peak_dbtp"`
	SamplePeakDBFS float64 `json:"sample_peak_dbfs"`
	AppliedGainDB  float64 `json:"applied_gain_db"`
	Passes         int     `json:"passes"`
	// Syntheses counts the passes that rendered the song in full, Replays the
	// passes that replayed the first pass's stored mix instead (see
	// render.MasterCache), and Repeats the passes that were not rendered
	// because they would have written the audio of an earlier pass (see
	// render.SameAudio); together they are Passes. PassLog has one entry per
	// pass, in order.
	Syntheses                 int            `json:"syntheses"`
	Replays                   int            `json:"replays"`
	Repeats                   int            `json:"repeats"`
	PassLog                   []loudnessPass `json:"pass_log,omitempty"`
	LargestLimiterReductionDB float64        `json:"largest_limiter_reduction_db"`
	MasterLimiterReductionDB  float64        `json:"master_limiter_reduction_db"`
	LastLimiterReductionDB    float64        `json:"last_limiter_reduction_db"`
	GainStage                 string         `json:"gain_stage"`
	limiterMode               bool
	maxLimiterReductionDB     float64
	maxInputGainDB            float64
	hasMaxInputGain           bool
	// Notes lists conditions that affect how to read the result.
	Notes        []string `json:"notes,omitempty"`
	DCCorrection struct {
		LeftFS  float64 `json:"left_fs"`
		RightFS float64 `json:"right_fs"`
	} `json:"dc_correction"`
	Bars       int   `json:"-"`
	From       int   `json:"-"`
	Frames     int64 `json:"-"`
	SampleRate int   `json:"-"`
	// PreLimiterOvers counts the samples that the safety limiter held at its
	// ceiling in the written render.
	PreLimiterOvers int64 `json:"-"`
	// Lanes is how the search's first synthesis used its lanes.
	Lanes render.LaneReport `json:"-"`
	// LaneTimings are the lane times of that same synthesis.
	LaneTimings render.LaneTimings `json:"-"`
}

// How a pass of the loudness search got its audio.
const (
	passSynthesized = "synthesized" // rendered the song in full
	passReplayed    = "replayed"    // replayed the first pass's stored mix (render.MasterCache)
	passRepeated    = "repeated"    // not rendered: it would have written the audio of an earlier pass
)

// loudnessPass is what one pass of the loudness search applied and measured.
// A measurement is nil when it is not a finite number, for example the
// loudness of a silent render.
type loudnessPass struct {
	GainDB         float64  `json:"gain_db"`
	IntegratedLUFS *float64 `json:"integrated_lufs"`
	TruePeakDBTP   *float64 `json:"true_peak_dbtp"`
	// Render is passSynthesized, passReplayed or passRepeated. SameAs is, for
	// a repeated pass, the number of the pass whose audio and measurement it
	// shares.
	Render string `json:"render"`
	SameAs int    `json:"same_as,omitempty"`
}

func newLoudnessPass(gain float64, measurement render.VerifyReport, how string, sameAs int) loudnessPass {
	finite := func(value float64) *float64 {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil
		}
		return &value
	}
	return loudnessPass{GainDB: gain, IntegratedLUFS: finite(measurement.IntegratedLUFS), TruePeakDBTP: finite(measurement.TruePeakDBTP), Render: how, SameAs: sameAs}
}

func (p loudnessPass) String() string {
	number := func(value *float64, unit string) string {
		if value == nil {
			return "unmeasurable"
		}
		return fmt.Sprintf("%.2f %s", *value, unit)
	}
	how := p.Render
	if p.Render == passRepeated {
		how = fmt.Sprintf("not rendered: same audio as pass %d", p.SameAs)
	}
	return fmt.Sprintf("gain %+.2f dB, %s, true peak %s, %s", p.GainDB, number(p.IntegratedLUFS, "LUFS"), number(p.TruePeakDBTP, "dBTP"), how)
}

func renderLoudnessFileReport(score *notation.Score, path string, opts render.Options, target renderTargetOptions, onPass func(int)) (loudnessFileReport, error) {
	return renderLoudnessFileReportWithShortfall(score, path, "", opts, target, onPass)
}

// renderLoudnessPass renders one pass into the candidate file and flushes the
// file to disk. It returns the first error of the render, the sync and the close.
func renderLoudnessPass(score *notation.Score, opts render.Options, candidatePath string) (render.Report, error) {
	file, err := openLoudnessPassFile(candidatePath)
	if err != nil {
		return render.Report{}, err
	}
	report, err := loudnessRenderPass(score, opts, file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return report, err
}

func renderStudioLoudnessFileReport(score *notation.Score, path string, opts render.Options, target renderTargetOptions, onPass func(int)) (loudnessFileReport, error) {
	return renderLoudnessFileReportWithShortfall(score, path, studioShortfallPath(path), opts, target, onPass)
}

// loudnessShortfallError reports a loudness render that wrote its best pass but
// missed the target. Reason is a stable code for JSON output. LimiterCeiling,
// when set, means the documented fix applies: the score has no master
// limiter, and one at the export's true-peak ceiling (in dBTP) would let the
// gain go in ahead of it. The message then ends with that fix.
type loudnessShortfallError struct {
	reason, message string
	limiterCeiling  *float64
	remedySummary   string  // limiterRemedySummaryFor the score, when limiterCeiling is set
	neededGainDB    float64 // the input gain the target needs, when limiterCeiling is set
	maxInputGainDB  float64 // configured input gain cap, or 0 for default
	hasMaxInputGain bool
	// limit is the limit that stopped the search, as a value with its unit,
	// for the JSON error's limit field (see shortfallLimit).
	limit string
	// noFile is set when the render left no file at the output path: a file
	// above its true-peak ceiling is not kept.
	noFile bool
}

func (e *loudnessShortfallError) Error() string {
	if e.limiterCeiling != nil {
		summary := e.remedySummary
		if summary == "" {
			summary = limiterRemedySummary(*e.limiterCeiling)
		}
		return e.message + "; " + summary
	}
	return e.message
}

// limiterRemedySummary is the fix docs/audio/mix-chain.md gives for a target
// that a score without a master limiter misses at the true-peak ceiling: the
// static gain keeps the crest factor, and a limiter as the last master insert
// lets the gain go in ahead of it; addeffect adds one.
func limiterRemedySummary(ceiling float64) string {
	return fmt.Sprintf("add a limiter with ceiling = %sdBTP, the export's true-peak ceiling, as the last master insert, so the gain goes in ahead of it and it holds that ceiling (docs/audio/mix-chain.md, Export loudness targets): cicada apply with an addeffect intent (effectkind limiter, inserton master, settings ceiling), or the same in the score text", formatDBTP(ceiling))
}

// formatDBTP writes a dBTP number as score text writes it.
func formatDBTP(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

// renderFailure is a render error with a stable reason code for JSON output.
type renderFailure struct{ reason, message string }

func (e *renderFailure) Error() string { return e.message }

func renderLoudnessFileReportWithShortfall(score *notation.Score, path, shortfallPath string, opts render.Options, target renderTargetOptions, onPass func(int)) (loudnessFileReport, error) {
	report := loudnessFileReport{TargetLUFS: target.LoudnessTarget}
	dir := filepath.Dir(path)
	removeStaleRenderFiles(dir)
	candidate, err := os.CreateTemp(dir, ".cicada-loudness-candidate-*")
	if err != nil {
		return report, err
	}
	candidatePath := candidate.Name()
	defer removeOnInterrupt(candidatePath)()
	if err := candidate.Close(); err != nil {
		os.Remove(candidatePath)
		return report, err
	}
	defer os.Remove(candidatePath)
	best, err := os.CreateTemp(dir, ".cicada-loudness-best-*")
	if err != nil {
		return report, err
	}
	bestPath := best.Name()
	defer removeOnInterrupt(bestPath)()
	if err := best.Close(); err != nil {
		os.Remove(bestPath)
		return report, err
	}
	defer os.Remove(bestPath)
	// CICADA_RENDER_NO_REUSE=1 renders every pass in full: no stored mix and
	// no repeated passes. The result is the same; it is there to work around,
	// and to bisect, a difference that the reuse would cause.
	reuse := renderReuseAllowed()

	var bestRender render.Report
	var bestMeasure render.VerifyReport
	bestGain, bestDelta, hasBest := 0.0, math.Inf(1), false
	var bestBiasL, bestBiasR float32
	var peakFallbackRender render.Report
	var peakFallbackMeasure render.VerifyReport
	peakFallbackExcess := math.Inf(1)
	peakFallbackGain := 0.0
	var peakFallbackBiasL, peakFallbackBiasR float32
	passes := 0
	gain := 0.0
	var biasL, biasR float32
	limiterMode := false
	gainPoint := project.GainAtMasterInput
	gainAheadOfClipper := false
	gainMax := maxExportGainDB
	if p, _ := project.FromScore(score); p != nil {
		gainPoint = project.MasterExportGainPoint(p)
		gainAheadOfClipper = project.MasterGainAheadOfClipper(p)
		if p.Master != nil {
			if level := p.Master.Mixer.Level; level != nil && level.Unit == "db" && level.Number != nil && *level.Number > 0 {
				gainMax -= *level.Number
			}
		}
		limiterMode = project.MasterHasLimiter(p)
		if ceiling, ok := project.LastMasterLimiterCeilingDBTP(p); ok && ceiling > target.TruePeakMaxDBTP {
			report.Notes = append(report.Notes, fmt.Sprintf("master limiter ceiling %.4g dBTP is above the export true-peak ceiling %.4g dBTP; the limiter cannot enforce the export ceiling, so the input gain is cut below the limiter threshold", ceiling, target.TruePeakMaxDBTP))
		}
	}
	// Every pass differs only in export gain and DC correction, and both enter
	// at or after the export gain point; everything ahead of it runs as in
	// playback. Passes after the first therefore replay the first pass's
	// stored signal at that point instead of synthesizing it again, on both
	// renderers, with or without a master chain (see render.MasterCache). The
	// cache only saves time. If its file cannot be created, every pass renders
	// in full.
	//
	// A finished capture keeps its file, next to the output, for the rest of the
	// search, and the file takes disk space that the export's own files need. A
	// pass, or the copy of a pass to the best-render file, that fails while the
	// cache exists therefore removes the cache and repeats that step without it,
	// and so does a pass that cannot read the cache back. Every later pass then
	// renders in full, as it does when the cache cannot be created.
	var masterCache *render.MasterCache
	if reuse {
		if cache, cacheErr := newLoudnessMasterCache(dir); cacheErr == nil {
			masterCache = cache
			defer masterCache.Close()
		}
	}
	dropMasterCache := func() {
		// Close empties the file before it removes it, so the space comes back
		// even when the removal fails; there is nothing more to do with its error.
		masterCache.Close()
		masterCache = nil
	}
	copyBest := func() error {
		defer stagetime.Start("render.copy_best")()
		err := copyLoudnessFile(candidatePath, bestPath)
		if err != nil && masterCache != nil {
			dropMasterCache()
			err = copyLoudnessFile(candidatePath, bestPath)
		}
		return err
	}
	// last is the most recent pass that was rendered. Its audio is in the
	// candidate file until the next rendered pass replaces it.
	var last struct {
		options     render.Options
		report      render.Report
		measurement render.VerifyReport
		pass        int
	}
	inputCapped := false
	prevGain, prevLUFS, hasPrev := 0.0, 0.0, false
	safeGain, hasSafe, lowestUnsafe, prevUnsafe := 0.0, false, math.Inf(1), false
	lowestUnsafeLUFS := math.Inf(1)
	// nearestUnsafe is the quietest pass that broke the true-peak ceiling or
	// the limiter maximum, and bracketClosed is set when the search stopped
	// because the safe and the unsafe gain met: together they say which limit
	// a missed target ran into.
	maxLimiter := target.maxLimiterReductionDB()
	maxInputGain := math.Min(target.maxInputGainDB(), gainMax)
	report.maxLimiterReductionDB = maxLimiter
	report.maxInputGainDB = maxInputGain
	report.hasMaxInputGain = true
	var nearestUnsafe *unsafeLoudnessPass
	bracketClosed := false
	var bestChainReduction, fallbackChainReduction float64
	for pass := 1; pass <= loudnessPassLimit; pass++ {
		passes = pass
		if onPass != nil {
			onPass(pass)
		}
		passOptions := opts
		passOptions.MasterGainDB = gain
		passOptions.MasterBiasL, passOptions.MasterBiasR = biasL, biasR
		passOptions.MasterCache = masterCache
		passOptions.Normalize = false
		var passReport render.Report
		var measurement render.VerifyReport
		how, sameAs := passSynthesized, 0
		if reuse && last.pass > 0 && render.SameAudio(score, last.options, passOptions) {
			// The gain moved by less than the renderer's gain factors can show,
			// so this pass would write the bytes that the last rendered pass
			// wrote, which the candidate file still holds, and measure the
			// same. The search goes on from that measurement unchanged.
			passReport, measurement, how, sameAs = last.report, last.measurement, passRepeated, last.pass
			report.Repeats++
		} else {
			replaysBefore := masterCache.Replays()
			passStart := time.Now()
			passReport, err = renderLoudnessPass(score, passOptions, candidatePath)
			if err == nil && masterCache.Replays() > replaysBefore {
				how = passReplayed
			}
			if err != nil && masterCache != nil {
				dropMasterCache()
				passOptions.MasterCache = nil
				passReport, err = renderLoudnessPass(score, passOptions, candidatePath)
			}
			if err != nil {
				return report, err
			}
			recordPassSpan(pass, how == passReplayed, passStart)
			if how == passReplayed {
				report.Replays++
			} else {
				report.Syntheses++
				if report.Syntheses == 1 {
					// Lanes run only when the song is synthesized: report
					// how the first synthesis used them.
					report.Lanes = passReport.LaneReport
					report.LaneTimings = passReport.LaneTimings
				}
			}
			endMeasure := startPassSpan(pass, "measure")
			measurement, err = render.MeasureRenderedWAV(candidatePath, passReport.SampleRate, opts.Bits)
			endMeasure()
			if err != nil {
				return report, err
			}
			if measurement.ClippedSamples != 0 {
				return report, fmt.Errorf("WAV contains %d full-scale clipped samples", measurement.ClippedSamples)
			}
			last.options, last.report, last.measurement, last.pass = passOptions, passReport, measurement, pass
		}
		report.PassLog = append(report.PassLog, newLoudnessPass(gain, measurement, how, sameAs))
		peakSafe := measurement.TruePeakDBTP <= target.TruePeakMaxDBTP
		dcSafe := measurement.DCDB <= -60
		// The guard reads the chain's last limiter, the one the export gain
		// drives; a limiter ahead of it runs as in playback, whatever the gain.
		chainReduction := passReport.MaxExportLimiterReductionDB
		limiterSafe := !limiterMode || chainReduction <= maxLimiter
		safe := peakSafe && dcSafe && limiterSafe
		if !(peakSafe && limiterSafe) && (nearestUnsafe == nil || gain < nearestUnsafe.gain) {
			nearestUnsafe = &unsafeLoudnessPass{gain: gain, lufs: measurement.IntegratedLUFS, truePeak: measurement.TruePeakDBTP, reduction: chainReduction, maxLimiter: maxLimiter, overPeak: !peakSafe, overLimiter: !limiterSafe}
		}
		if dcSafe && !(peakSafe && limiterSafe) && !hasBest {
			excess := math.Max(0, measurement.TruePeakDBTP-target.TruePeakMaxDBTP) + math.Max(0, chainReduction-maxLimiter)
			if excess < peakFallbackExcess {
				if err := copyBest(); err != nil {
					return report, err
				}
				peakFallbackRender, peakFallbackMeasure, peakFallbackGain = passReport, measurement, gain
				peakFallbackBiasL, peakFallbackBiasR, peakFallbackExcess = biasL, biasR, excess
				fallbackChainReduction = chainReduction
			}
		}
		if safe {
			delta := math.Abs(measurement.IntegratedLUFS - target.LoudnessTarget)
			if !hasBest || delta < bestDelta {
				if err := copyBest(); err != nil {
					return report, err
				}
				bestRender, bestMeasure, bestGain, bestDelta, bestBiasL, bestBiasR, hasBest = passReport, measurement, gain, delta, biasL, biasR, true
				bestChainReduction = chainReduction
			}
			if delta <= target.Tolerance {
				break
			}
		}
		if limiterMode && hasBest && limiterTargetOutOfReach(target, bestMeasure.IntegratedLUFS, bestChainReduction, lowestUnsafeLUFS) {
			break
		}
		pendingDC := !dcSafe
		if !dcSafe {
			// Both renderers add the bias after the master chain and every
			// gain stage, so it reaches the output at unity gain.
			biasL -= float32(measurement.DCLeft)
			biasR -= float32(measurement.DCRight)
		}
		if limiterMode {
			next := gain
			gainOK := peakSafe && limiterSafe
			if gainOK {
				if !hasSafe || gain > safeGain {
					safeGain, hasSafe = gain, true
				}
			} else if gain <= lowestUnsafe {
				lowestUnsafe = gain
				lowestUnsafeLUFS = measurement.IntegratedLUFS
			}
			switch {
			case !gainOK:
				// Subtracting the excess alone can crawl: while the master
				// limiter holds the output at its own ceiling the peak barely
				// moves with the input gain. Step at least by the loudness
				// overage, then bracket between the known safe and unsafe gains.
				cut := 0.0
				if !peakSafe {
					cut = measurement.TruePeakDBTP - target.TruePeakMaxDBTP + 0.05
				}
				if !limiterSafe {
					cut = math.Max(cut, chainReduction-maxLimiter+0.05)
				}
				if over := measurement.IntegratedLUFS - target.LoudnessTarget; over > cut {
					cut = over
				}
				next = gain - cut
				if hasSafe {
					if mid := (safeGain + gain) / 2; next <= safeGain || prevUnsafe && next > mid {
						next = mid
					}
				}
			default:
				slope := 1.0
				if hasPrev && math.Abs(gain-prevGain) > 0.05 {
					slope = math.Max(0.2, math.Min(1, (measurement.IntegratedLUFS-prevLUFS)/(gain-prevGain)))
				}
				next = gain + (target.LoudnessTarget-measurement.IntegratedLUFS)/slope
				if next >= lowestUnsafe {
					next = (gain + lowestUnsafe) / 2
				}
			}
			prevUnsafe = !gainOK
			if hasSafe && lowestUnsafe-safeGain < 0.02 {
				bracketClosed = true
				break
			}
			if math.IsNaN(next) || math.IsInf(next, 0) {
				break
			}
			prevGain, prevLUFS, hasPrev = gain, measurement.IntegratedLUFS, true
			if next > maxInputGain {
				if gain >= maxInputGain {
					inputCapped = true
					if pendingDC && pass < loudnessPassLimit {
						// The capped pass failed the DC check; render it
						// again with the new corrections before stopping.
						continue
					}
					break
				}
				next, inputCapped = maxInputGain, true
			}
			gain = math.Max(-120, next)
			continue
		}
		if !peakSafe {
			gain -= noLimiterCutDB(passReport.Peak, measurement.TruePeakDBTP, target.TruePeakMaxDBTP, measurement.IntegratedLUFS-target.LoudnessTarget)
		} else if measurement.IntegratedLUFS < target.LoudnessTarget-target.Tolerance {
			headroom := target.TruePeakMaxDBTP - measurement.TruePeakDBTP - 0.05
			if headroom <= 0 {
				break
			}
			gain += math.Min(target.LoudnessTarget-measurement.IntegratedLUFS, headroom)
		} else {
			gain += target.LoudnessTarget - measurement.IntegratedLUFS
		}
		// When the next gain equals the last one (a capped gain at the
		// maximum, for example), the remaining passes are not rendered again:
		// the search counts them as repeated passes (see Repeats), so the
		// pass count stays what readers of the report expect.
		gain = math.Max(-120, math.Min(gainMax, gain))
	}
	if !hasBest {
		if math.IsInf(peakFallbackExcess, 1) {
			return report, &renderFailure{reason: "true_peak_and_dc_unmet", message: fmt.Sprintf("could not meet the true-peak ceiling %.2f dBTP and -60 dBFS DC limit in %d passes", target.TruePeakMaxDBTP, passes)}
		}
		bestRender, bestMeasure, bestGain = peakFallbackRender, peakFallbackMeasure, peakFallbackGain
		bestBiasL, bestBiasR = peakFallbackBiasL, peakFallbackBiasR
		bestChainReduction = fallbackChainReduction
		bestDelta = math.Abs(bestMeasure.IntegratedLUFS - target.LoudnessTarget)
		hasBest = true
	}
	shortfallErr := (*loudnessShortfallError)(nil)
	if math.IsNaN(bestMeasure.IntegratedLUFS) || math.IsInf(bestMeasure.IntegratedLUFS, 0) {
		shortfallErr = &loudnessShortfallError{reason: "loudness_unmeasurable", message: fmt.Sprintf("loudness target %.2f LUFS was not reached: render has no measurable loudness", target.LoudnessTarget)}
		if bestMeasure.TruePeakDBTP > target.TruePeakMaxDBTP {
			shortfallErr.message += fmt.Sprintf("; true peak %.2f dBTP also exceeds ceiling %.2f dBTP", bestMeasure.TruePeakDBTP, target.TruePeakMaxDBTP)
		}
	} else if bestMeasure.TruePeakDBTP > target.TruePeakMaxDBTP {
		shortfallErr = &loudnessShortfallError{reason: "true_peak_over_ceiling", message: fmt.Sprintf("true peak %.2f dBTP exceeds ceiling %.2f dBTP", bestMeasure.TruePeakDBTP, target.TruePeakMaxDBTP)}
	} else if limiterMode && bestChainReduction > maxLimiter {
		shortfallErr = &loudnessShortfallError{reason: "limiter_reduction_over_maximum", message: fmt.Sprintf("master limiter gain reduction %.2f dB exceeds the %.1f dB maximum; achieved %.2f LUFS (target %.2f LUFS)", bestChainReduction, maxLimiter, bestMeasure.IntegratedLUFS, target.LoudnessTarget)}
	} else if limiterMode && bestDelta > target.Tolerance && bestMeasure.IntegratedLUFS < target.LoudnessTarget && (inputCapped || bestChainReduction >= maxLimiter-0.5) {
		guard := fmt.Sprintf("the %.1f dB maximum master limiter gain reduction", maxLimiter)
		reason := "loudness_shortfall_at_limiter_maximum"
		if inputCapped && bestChainReduction < maxLimiter-0.5 {
			guard = fmt.Sprintf("the +%s dB input gain cap ahead of the last master limiter", strconv.FormatFloat(maxInputGain, 'f', -1, 64))
			reason = "loudness_shortfall_at_input_gain_cap"
		}
		shortfallErr = &loudnessShortfallError{reason: reason, message: fmt.Sprintf("loudness target shortfall %.2f LU: achieved %.2f LUFS at %s (master limiter reduction %.2f dB, target %.2f LUFS)", target.LoudnessTarget-bestMeasure.IntegratedLUFS, bestMeasure.IntegratedLUFS, guard, bestChainReduction, target.LoudnessTarget)}
		if reason == "loudness_shortfall_at_input_gain_cap" {
			// All the gain reaches the last limiter, which still has room, so
			// the level ahead of it is what is short. The chain already has a
			// limiter, so adding one is not the fix.
			shortfallErr.message += fmt.Sprintf("; raise track levels, or the master level (up to +6 dB), by about %.1f dB, or lower the target to %.2f LUFS", target.LoudnessTarget-bestMeasure.IntegratedLUFS, bestMeasure.IntegratedLUFS)
		}
	} else if bestDelta > target.Tolerance {
		shortfall := target.LoudnessTarget - bestMeasure.IntegratedLUFS
		if shortfall > target.Tolerance && bestMeasure.TruePeakDBTP >= target.TruePeakMaxDBTP-0.1 {
			shortfallErr = &loudnessShortfallError{reason: "loudness_shortfall_at_true_peak_ceiling", message: fmt.Sprintf("loudness target shortfall %.2f LU: achieved %.2f LUFS at true-peak ceiling %.2f dBTP (target %.2f LUFS)", shortfall, bestMeasure.IntegratedLUFS, bestMeasure.TruePeakDBTP, target.LoudnessTarget)}
		} else {
			shortfallErr = missedLoudnessTarget(loudnessMiss{target: target, limiterMode: limiterMode, passes: passes, bestLUFS: bestMeasure.IntegratedLUFS, bestGain: bestGain, bestReduction: bestChainReduction, gainMax: gainMax, nearestUnsafe: nearestUnsafe, bracketClosed: bracketClosed})
		}
		if shortfallErr.reason == "loudness_shortfall_at_true_peak_ceiling" && !limiterMode && target.TruePeakMaxDBTP >= -12 && target.TruePeakMaxDBTP <= 0 {
			// Without a limiter the static gain stops at the ceiling; with one,
			// the limiter already holds it, so a limiter is not the fix. A
			// limiter's ceiling is -12 to 0 dBTP.
			ceiling := target.TruePeakMaxDBTP
			shortfallErr.limiterCeiling = &ceiling
			// The gain the target needs from the material's level at unity;
			// past the input gain cap a limiter alone cannot supply it.
			shortfallErr.neededGainDB = target.LoudnessTarget - (bestMeasure.IntegratedLUFS - bestGain)
			shortfallErr.maxInputGainDB = maxInputGain
			shortfallErr.hasMaxInputGain = true
			shortfallErr.remedySummary = limiterRemedySummaryForMaxGain(score, ceiling, shortfallErr.neededGainDB, maxInputGain)
		}
	}
	if shortfallErr != nil {
		shortfallErr.limit = shortfallLimit(shortfallErr.reason, target)
		if shortfallErr.reason == "loudness_shortfall_at_input_gain_cap" {
			shortfallErr.limit = "+" + strconv.FormatFloat(maxInputGain, 'f', -1, 64) + "dB"
		}
		if shortfallErr.reason == "loudness_shortfall_at_gain_maximum" {
			shortfallErr.limit = "+" + strconv.FormatFloat(gainMax, 'f', -1, 64) + "dB"
		}
	}
	destination := path
	if shortfallErr != nil && shortfallPath != "" {
		destination = shortfallPath
	}
	if shortfallErr != nil && bestMeasure.TruePeakDBTP > target.TruePeakMaxDBTP && shortfallPath == "" {
		// A file above its true-peak ceiling is not a deliverable: leave
		// nothing at the output path. The best file is removed on return.
		shortfallErr.message += "; no file was written"
		shortfallErr.noFile = true
	} else {
		if info, err := os.Stat(destination); err == nil {
			if err := os.Chmod(bestPath, info.Mode().Perm()); err != nil {
				return report, err
			}
		} else if !os.IsNotExist(err) {
			return report, err
		} else if err := os.Chmod(bestPath, renderedFileMode); err != nil {
			return report, err
		}
		if err := os.Rename(bestPath, destination); err != nil {
			return report, err
		}
	}
	report.AchievedLUFS = bestMeasure.IntegratedLUFS
	report.TruePeakDBTP = bestMeasure.TruePeakDBTP
	report.SamplePeakDBFS = bestMeasure.PeakDB
	report.AppliedGainDB = bestGain
	report.Passes = passes
	report.LargestLimiterReductionDB = math.Max(bestRender.MaxLimiterGainReductionDB, bestRender.MaxMasterChainLimiterReductionDB)
	report.MasterLimiterReductionDB = bestRender.MaxMasterChainLimiterReductionDB
	report.LastLimiterReductionDB = bestRender.MaxExportLimiterReductionDB
	report.GainStage = "master_input"
	report.limiterMode = limiterMode
	switch gainPoint {
	case project.GainBeforeLastLimiter:
		report.GainStage = "before_last_limiter"
		if gainAheadOfClipper {
			report.GainStage = "before_clipper"
		}
	case project.GainAfterChain:
		report.GainStage = "post_chain"
	}
	report.DCCorrection.LeftFS, report.DCCorrection.RightFS = float64(bestBiasL), float64(bestBiasR)
	report.PreLimiterOvers = bestRender.PreLimiterOvers
	report.Bars, report.From, report.Frames, report.SampleRate = bestRender.Bars, bestRender.From, bestRender.Frames, bestRender.SampleRate
	if shortfallErr != nil {
		return report, shortfallErr
	}
	return report, nil
}

// limiterTargetOutOfReach reports whether a limiter search can stop because no
// safe gain reaches the loudness target.
//
// The loudest safe render and the quietest render that broke a guard rail (true
// peak or limiter reduction) are both still below the tolerance band. Loudness
// and limiter reduction only rise with the input gain, so every safe gain
// renders no louder than the unsafe one, and the target is out of reach. The
// safe render also sits within 0.5 dB of the reduction maximum, the margin that
// already makes the final report a limiter shortfall, so more bisection steps
// would add little loudness and only repeat that shortfall.
// shortfallLimit is the limit a shortfall code names, as a value with its
// unit, for the JSON error's limit field: the 6 dB limiter maximum, the +12 dB
// input gain cap, the +24 dB maximum export gain, the true-peak ceiling, or the
// number of passes. It is empty for a code that names no limit.
func shortfallLimit(reason string, target renderTargetOptions) string {
	switch reason {
	case "limiter_reduction_over_maximum", "loudness_shortfall_at_limiter_maximum":
		return strconv.FormatFloat(target.maxLimiterReductionDB(), 'f', -1, 64) + "dB"
	case "loudness_shortfall_at_input_gain_cap":
		return "+" + strconv.FormatFloat(target.maxInputGainDB(), 'f', -1, 64) + "dB"
	case "loudness_shortfall_at_gain_maximum":
		return "+" + strconv.FormatFloat(maxExportGainDB, 'f', -1, 64) + "dB"
	case "true_peak_over_ceiling", "loudness_shortfall_at_true_peak_ceiling":
		return formatDBTP(target.TruePeakMaxDBTP) + "dBTP"
	case "loudness_target_missed_at_pass_limit":
		return strconv.Itoa(loudnessPassLimit) + " passes"
	}
	return ""
}

func limiterTargetOutOfReach(target renderTargetOptions, bestLUFS, bestChainReduction, lowestUnsafeLUFS float64) bool {
	band := target.LoudnessTarget - target.Tolerance
	return bestLUFS < band && lowestUnsafeLUFS < band && bestChainReduction >= target.maxLimiterReductionDB()-0.5
}

// unsafeLoudnessPass is a loudness pass that broke the true-peak ceiling
// (overPeak) or the last master limiter's configured reduction maximum (overLimiter).
type unsafeLoudnessPass struct {
	gain, lufs, truePeak, reduction, maxLimiter float64
	overPeak, overLimiter                       bool
}

// describe says what the pass measured and which limit it broke.
func (u unsafeLoudnessPass) describe() string {
	broke := ""
	if u.overLimiter {
		maxLimiter := u.maxLimiter
		if maxLimiter == 0 {
			maxLimiter = maxExportLimiterReductionDB
		}
		broke = fmt.Sprintf("reduced %.2f dB at the master limiter, over the %.1f dB maximum", u.reduction, maxLimiter)
	}
	if u.overPeak {
		if broke != "" {
			broke += " and "
		}
		broke += fmt.Sprintf("peaked at %.2f dBTP, over the true-peak ceiling", u.truePeak)
	}
	return fmt.Sprintf("the next louder pass, at %+.2f dB, reached %.2f LUFS but %s", u.gain, u.lufs, broke)
}

// loudnessMiss is what a loudness search knows when it ends outside the
// tolerance and no other rule (unmeasurable loudness, a true peak over the
// ceiling, the limiter maximum at the best pass, the input gain cap, the
// true-peak ceiling at the best pass) has named the limit.
type loudnessMiss struct {
	target                            renderTargetOptions
	limiterMode                       bool
	passes                            int
	bestLUFS, bestGain, bestReduction float64
	gainMax                           float64
	nearestUnsafe                     *unsafeLoudnessPass
	bracketClosed                     bool
}

// missedLoudnessTarget names the limit that stopped a search that missed its
// target, so that every miss says what to change:
//   - loudness_shortfall_at_gain_maximum: without a master limiter the gain
//     reached the +24 dB maximum export gain and the mix is still too quiet;
//   - loudness_shortfall_at_limiter_maximum or
//     loudness_shortfall_at_true_peak_ceiling: a louder pass broke that limit
//     while it was still too quiet, or the safe and unsafe gains met;
//   - loudness_target_missed_at_pass_limit: the search used all its passes
//     before it reached the tolerance;
//   - loudness_target_missed: none of these, which the search's rules do not
//     produce today; the message still names the nearest louder pass.
func missedLoudnessTarget(m loudnessMiss) *loudnessShortfallError {
	target := m.target.LoudnessTarget
	band := target - m.target.Tolerance
	below := m.bestLUFS < target
	shortfall := target - m.bestLUFS
	louder := m.nearestUnsafe
	if louder != nil && louder.gain <= m.bestGain {
		louder = nil
	}
	gainMax := m.gainMax
	if gainMax == 0 {
		gainMax = maxExportGainDB
	}
	if below && !m.limiterMode && m.bestGain >= gainMax {
		return &loudnessShortfallError{reason: "loudness_shortfall_at_gain_maximum", message: fmt.Sprintf("loudness target shortfall %.2f LU: achieved %.2f LUFS at the +%s dB maximum export gain (target %.2f LUFS); the mix is too quiet for the target: raise the master level or the track levels by at least %.1f dB", shortfall, m.bestLUFS, strconv.FormatFloat(gainMax, 'f', -1, 64), target, shortfall)}
	}
	if below && louder != nil && (m.bracketClosed || louder.lufs < band) {
		if louder.overLimiter {
			return &loudnessShortfallError{reason: "loudness_shortfall_at_limiter_maximum", message: fmt.Sprintf("loudness target shortfall %.2f LU: achieved %.2f LUFS at the %.1f dB maximum master limiter gain reduction (master limiter reduction %.2f dB, target %.2f LUFS); %s", shortfall, m.bestLUFS, m.target.maxLimiterReductionDB(), m.bestReduction, target, louder.describe())}
		}
		return &loudnessShortfallError{reason: "loudness_shortfall_at_true_peak_ceiling", message: fmt.Sprintf("loudness target shortfall %.2f LU: achieved %.2f LUFS at the true-peak ceiling %.2f dBTP (target %.2f LUFS); %s", shortfall, m.bestLUFS, m.target.TruePeakMaxDBTP, target, louder.describe())}
	}
	missed := math.Abs(shortfall)
	next := ""
	if louder != nil {
		next = "; " + louder.describe()
	}
	if m.passes >= loudnessPassLimit {
		return &loudnessShortfallError{reason: "loudness_target_missed_at_pass_limit", message: fmt.Sprintf("loudness target %.2f LUFS missed by %.2f LU (tolerance %.2f LU) at the %d-pass search limit: achieved %.2f LUFS at %+.2f dB%s; the search stops after %d passes, so a --loudness-tolerance of at least %.2f LU accepts this result", target, missed, m.target.Tolerance, loudnessPassLimit, m.bestLUFS, m.bestGain, next, loudnessPassLimit, math.Ceil(float64(missed*100)-1e-6)/100)}
	}
	return &loudnessShortfallError{reason: "loudness_target_missed", message: fmt.Sprintf("loudness target %.2f LUFS missed by %.2f LU (tolerance %.2f LU); achieved %.2f LUFS at %+.2f dB%s", target, missed, m.target.Tolerance, m.bestLUFS, m.bestGain, next)}
}

func copyRenderFile(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	if copyErr == nil {
		copyErr = output.Sync()
	}
	closeErr := output.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func renderArgs(args []string, wantBits int) (string, render.Options, *renderTargetOptions) {
	output, opts, target, _ := renderArgsDelivery(args, wantBits)
	return output, opts, target
}

// renderArgsDelivery is renderArgs with the --meta values of render. stems
// takes none.
func renderArgsDelivery(args []string, wantBits int) (string, render.Options, *renderTargetOptions, deliveryRequest) {
	args, tags, err := takeMetaFlags(args)
	if err == nil && wantBits == 32 && len(tags) > 0 {
		err = errors.New("usage: cicada stems takes no --meta; metadata goes in a rendered .wav or .flac")
	}
	var output string
	var opts render.Options
	var target *renderTargetOptions
	if err == nil {
		output, opts, target, err = parseRenderArgs(args, wantBits, os.Stderr)
	}
	if err == nil {
		if refusal := checkMetaForOutput(output, tags); refusal != nil {
			err = refusal
		}
	}
	var badCap *residentPCMArgError
	if errors.As(err, &badCap) {
		fmt.Fprintf(os.Stderr, "cicada: %v\n", badCap.err)
		exitProcess(2)
	}
	var badRange *flagRangeError
	if errors.As(err, &badRange) {
		fmt.Fprintf(os.Stderr, "cicada: %v\n", badRange)
		exitProcess(2)
	}
	var badFormat *outputFormatError
	if errors.As(err, &badFormat) {
		fmt.Fprintf(os.Stderr, "cicada: %v\n", badFormat)
		exitProcess(2)
	}
	var badList *trackListArgError
	if errors.As(err, &badList) {
		fmt.Fprintf(os.Stderr, "cicada: --tracks: %v\n", badList.err)
		exitProcess(2)
	}
	var badJobs *jobsArgError
	if errors.As(err, &badJobs) {
		fmt.Fprintf(os.Stderr, "cicada: %v\n", badJobs)
		exitProcess(2)
	}
	if err != nil {
		if strings.HasPrefix(err.Error(), "usage: --") {
			fmt.Fprintln(os.Stderr, err)
		}
		usage()
	}
	return output, opts, target, deliveryRequest{Tags: tags}
}

// residentPCMArgError is a bad --max-resident-pcm value.
type residentPCMArgError struct{ err error }

// trackListArgError is a --tracks list with an empty or repeated name.
type trackListArgError struct{ err error }

func (e *trackListArgError) Error() string { return "--tracks: " + e.err.Error() }

func (e *residentPCMArgError) Error() string { return e.err.Error() }

// flagRangeError is a flag value outside the range the command takes, such
// as --tail 61s. --json reports it with the code flag_out_of_range and the
// flag, the value, the bound it crosses and the limit as fields.
type flagRangeError struct {
	flag  string // the flag, such as --tail
	value string // the value as given
	bound string // "maximum" or "minimum"
	limit string // the bound's value, such as 60s
	takes string // the range the flag takes, such as 0s to 60s
}

func (e *flagRangeError) Error() string {
	if e.bound == "" {
		return fmt.Sprintf("%s %s is not a value %s takes; %s takes %s", e.flag, e.value, e.flag, e.flag, e.takes)
	}
	verb := "exceeds"
	if e.bound == "minimum" {
		verb = "is below"
	}
	return fmt.Sprintf("%s %s %s the %s %s; %s takes %s", e.flag, e.value, verb, e.limit, e.bound, e.flag, e.takes)
}

// choiceRangeError is nil when value is one of the choices. Otherwise it is
// the flagRangeError of a flag that takes a few values between low and high:
// below low it crosses the minimum, above high the maximum, and a value
// between them that is not a choice has no bound to name.
func choiceRangeError(flagName string, value, low, high int, takes string, choices ...int) *flagRangeError {
	for _, choice := range choices {
		if value == choice {
			return nil
		}
	}
	failure := &flagRangeError{flag: flagName, value: strconv.Itoa(value), takes: takes}
	switch {
	case value < low:
		failure.bound, failure.limit = "minimum", strconv.Itoa(low)
	case value > high:
		failure.bound, failure.limit = "maximum", strconv.Itoa(high)
	}
	return failure
}

// outputFormatError is a render output name that does not end in .wav or
// .flac. render writes WAV and FLAC files only.
type outputFormatError struct{ path string }

func (e *outputFormatError) Error() string {
	ext := filepath.Ext(e.path)
	if ext == "" {
		return fmt.Sprintf("unsupported output format: %s has no extension; render writes WAV or FLAC files, so name the output with .wav or .flac, for example mix.wav", e.path)
	}
	return fmt.Sprintf("unsupported output format %s: render writes WAV or FLAC files, so name the output with .wav or .flac, for example mix.wav", ext)
}

// tailRangeError is the error of a --tail value outside 0 to
// render.MaxTailSeconds.
func tailRangeError(value string, duration time.Duration) *flagRangeError {
	maximum := render.FormatTailSeconds(render.MaxTailSeconds)
	failure := &flagRangeError{flag: "--tail", value: value, bound: "maximum", limit: maximum, takes: "0s to " + maximum}
	if duration < 0 {
		failure.bound, failure.limit = "minimum", "0s"
	}
	return failure
}

// parseRenderArgs reads the flags of render and stems. A usage error comes
// back as an error instead of exiting, for --json.
func parseRenderArgs(args []string, wantBits int, warning io.Writer) (string, render.Options, *renderTargetOptions, error) {
	errUsage := errors.New("usage: cicada render <score.cicada> -o <out.wav> [flags]")
	if wantBits == 32 {
		errUsage = errors.New("usage: cicada stems <score.cicada> -o <directory> [flags]")
	}
	args, residentPCM, err := parseMaxResidentPCM(args)
	if err != nil {
		return "", render.Options{}, nil, &residentPCMArgError{err}
	}
	flags := flag.NewFlagSet("render", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	output := flags.String("o", "", "output WAV; the name ends in .wav")
	rate := flags.Int("rate", 48_000, "sample rate")
	bits := flags.Int("bits", wantBits, "WAV bit depth")
	bars := flags.Int("bars", 0, "bars to render; 0 is the remaining song")
	from := flags.Int("from", 1, "one-based start bar; 1 is the first bar")
	tail := flags.String("tail", "3s", "tail duration")
	dither := flags.Bool("dither", true, "deterministic TPDF dither for integer PCM")
	normalize := flags.Bool("normalize", false, "peak normalize output to -1 dBFS")
	samplerBaseline := flags.Bool("sampler-baseline", false, "listening comparison: one fixed sample layer/take, 2 ms release")
	block := flags.Int("block", 4096, "offline render block size")
	loudness := flags.Float64("loudness", math.NaN(), "target integrated loudness in LUFS")
	truePeak := flags.Float64("true-peak-max", -1, "maximum true peak in dBTP; with --loudness, the ceiling of the search, and alone, a ceiling the render is held to")
	loudnessTolerance := flags.Float64("loudness-tolerance", 0.5, "loudness target tolerance in LU")
	maxLimiterReduction := flags.Float64("max-limiter-reduction", maxExportLimiterReductionDB, "maximum master limiter gain reduction in dB for loudness rendering")
	maxInputGain := flags.Float64("max-input-gain", maxExportInputGainDB, "maximum export input gain in dB ahead of the last master limiter")
	exportName := flags.String("export", "", "named export settings block")
	tracks := flags.String("tracks", "", "stems only: write only these tracks' stems and master.wav")
	jobsText := flags.String("jobs", "", "render lanes: auto or a count; absent renders serially")
	var macros macroFlagValue
	flags.Var(&macros, "macro", "override a live macro value as name=value (0 to 1, repeatable)")
	state := flags.String("state", "", "hold a named live state's scene steady")
	if err := flags.Parse(args); err != nil || *output == "" || len(flags.Args()) != 0 || (wantBits != 32 && *tracks != "") {
		if macros.rangeErr != nil {
			return "", render.Options{}, nil, macros.rangeErr
		}
		return "", render.Options{}, nil, errUsage
	}
	if wantBits != 32 && strings.ToLower(filepath.Ext(*output)) != ".wav" && !isFLACPath(*output) {
		return "", render.Options{}, nil, &outputFormatError{path: *output}
	}
	if err := choiceRangeError("--bits", *bits, 16, 32, "16, 24 or 32", 16, 24, 32); err != nil {
		return "", render.Options{}, nil, err
	}
	if wantBits != 32 && isFLACPath(*output) && *bits == 32 {
		// FLAC holds integer samples: a float render has no FLAC form.
		return "", render.Options{}, nil, &flagRangeError{flag: "--bits", value: "32", bound: "maximum", limit: "24", takes: "16 or 24 with a .flac output"}
	}
	if err := choiceRangeError("--rate", *rate, 44_100, 96_000, "44100, 48000 or 96000", 44_100, 48_000, 96_000); err != nil {
		return "", render.Options{}, nil, err
	}
	visited := map[string]bool{}
	flags.Visit(func(value *flag.Flag) {
		visited[value.Name] = true
	})
	if math.IsNaN(*maxLimiterReduction) || math.IsInf(*maxLimiterReduction, 0) {
		return "", render.Options{}, nil, errUsage
	}
	if *maxLimiterReduction < 0.5 || *maxLimiterReduction > 12.0 {
		bound, limit := "maximum", "12"
		if *maxLimiterReduction < 0.5 {
			bound, limit = "minimum", "0.5"
		}
		return "", render.Options{}, nil, &flagRangeError{flag: "--max-limiter-reduction", value: strconv.FormatFloat(*maxLimiterReduction, 'g', -1, 64), bound: bound, limit: limit, takes: "0.5 to 12"}
	}
	if math.IsNaN(*maxInputGain) || math.IsInf(*maxInputGain, 0) {
		return "", render.Options{}, nil, errUsage
	}
	if *maxInputGain < 0 || *maxInputGain > 24.0 {
		bound, limit := "maximum", "24"
		if *maxInputGain < 0 {
			bound, limit = "minimum", "0"
		}
		return "", render.Options{}, nil, &flagRangeError{flag: "--max-input-gain", value: strconv.FormatFloat(*maxInputGain, 'g', -1, 64), bound: bound, limit: limit, takes: "0 to 24"}
	}
	// An empty or repeated name is a malformed list, a usage error; an
	// unknown name is found against the score when it renders.
	if err := render.CheckTrackNames(splitTrackList(*tracks), splitTrackList(*tracks)); err != nil {
		return "", render.Options{}, nil, &trackListArgError{err}
	}
	jobs, err := parseJobs(*jobsText)
	if err != nil {
		return "", render.Options{}, nil, err
	}
	fromBar, err := cliBarOffset(*from, flags, warning)
	if err != nil {
		return "", render.Options{}, nil, errUsage
	}
	duration, err := time.ParseDuration(*tail)
	if err != nil {
		return "", render.Options{}, nil, errUsage
	}
	if duration < 0 || duration.Seconds() > render.MaxTailSeconds {
		return "", render.Options{}, nil, tailRangeError(*tail, duration)
	}
	// Every delivery option resolves independently: whether it was supplied
	// (visited), not its placeholder value, decides whether it wins over a
	// score export, a preset and the defaults below. Explicit false and zero
	// values are preserved for applyExportTarget to resolve against the
	// export; the defaults here are placeholders that resolution replaces
	// for any option that was not supplied.
	var target *renderTargetOptions
	finite := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
	badTarget := false
	if visited["loudness"] && (!finite(*loudness) || *normalize) {
		badTarget = true
	}
	if visited["true-peak-max"] && (!finite(*truePeak) || *normalize) {
		badTarget = true
	}
	if (visited["loudness"] || *exportName != "") && visited["loudness-tolerance"] && (!finite(*loudnessTolerance) || *loudnessTolerance < 0 || *loudnessTolerance > 10) {
		return "", render.Options{}, nil, fmt.Errorf("usage: --loudness-tolerance takes 0 to 10 LU, got %g", *loudnessTolerance)
	}
	if badTarget {
		return "", render.Options{}, nil, errUsage
	}
	if visited["loudness"] || visited["true-peak-max"] || *exportName != "" {
		tolerance := delivery.DefaultToleranceLU
		if visited["loudness-tolerance"] {
			tolerance = *loudnessTolerance
		}
		ceiling := -1.0
		if visited["true-peak-max"] {
			ceiling = *truePeak
		}
		loudnessTarget := 0.0
		if visited["loudness"] {
			loudnessTarget = *loudness
		}
		target = &renderTargetOptions{
			LoudnessTarget:       loudnessTarget,
			TruePeakMaxDBTP:      ceiling,
			Tolerance:            tolerance,
			Loudness:             visited["loudness"],
			TruePeakOnly:         visited["true-peak-max"] && !visited["loudness"],
			ExportName:           *exportName,
			ExplicitRate:         visited["rate"],
			ExplicitBits:         visited["bits"],
			ExplicitTail:         visited["tail"],
			ExplicitNormalize:    visited["normalize"],
			ExplicitLoudness:     visited["loudness"],
			ExplicitTruePeak:     visited["true-peak-max"],
			ExplicitTolerance:    visited["loudness-tolerance"],
			ExplicitMaxInputGain: visited["max-input-gain"],
		}
	}
	if wantBits == 32 && target == nil {
		// Without a delivery target these tune nothing. --loudness-tolerance
		// stays accepted at any value, as it was before stems took a target,
		// and a warning says so: the range above is checked only where a
		// loudness target or an export makes it matter. The two limits were
		// refused then and still are.
		if visited["max-limiter-reduction"] || visited["max-input-gain"] {
			return "", render.Options{}, nil, errUsage
		}
		if visited["loudness-tolerance"] {
			fmt.Fprintln(warning, "warning: --loudness-tolerance has no effect without --loudness, --true-peak-max or --export")
		}
	}
	if target != nil {
		target.MaxLimiterReductionDB = *maxLimiterReduction
		target.MaxInputGainDB = *maxInputGain
		target.Stems = wantBits == 32
		target.FLACOutput = wantBits != 32 && isFLACPath(*output)
	}
	return *output, render.Options{SampleRate: *rate, Bits: *bits, Bars: *bars, From: fromBar, TailSec: duration.Seconds(), Dither: dither, Normalize: *normalize, Block: *block, SamplerBaseline: *samplerBaseline, MaxResidentPCM: residentPCM, Jobs: jobs, StemTracks: splitTrackList(*tracks), Macros: macros.values, State: *state}, target, nil
}

type macroFlagValue struct {
	values   map[string]float64
	rangeErr *flagRangeError
}

func (m *macroFlagValue) String() string { return "" }

func (m *macroFlagValue) Set(arg string) error {
	name, raw, ok := strings.Cut(arg, "=")
	name, raw = strings.TrimSpace(name), strings.TrimSpace(raw)
	if !ok || name == "" || raw == "" {
		return fmt.Errorf("--macro requires name=value")
	}
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return fmt.Errorf("--macro %s: invalid number %q", name, raw)
	}
	if val < 0 || val > 1 {
		bound, limit := "maximum", "1"
		if val < 0 {
			bound, limit = "minimum", "0"
		}
		m.rangeErr = &flagRangeError{flag: "--macro", value: raw, bound: bound, limit: limit, takes: "0 to 1"}
		return m.rangeErr
	}
	if m.values == nil {
		m.values = map[string]float64{}
	}
	m.values[name] = val
	return nil
}

func verifyWAVCommand(args []string) {
	if len(args) < 1 {
		usage()
	}
	path := args[0]
	flags := flag.NewFlagSet("verify-wav", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	rate := flags.Int("rate", 48_000, "sample rate")
	bits := flags.Int("bits", 24, "PCM bit depth")
	bars := flags.Int("bars", 0, "expected bars")
	from := flags.Int("from", 1, "one-based start bar; 1 is the first bar")
	tail := flags.String("tail", "3s", "expected tail")
	peak := flags.Float64("peak-max-db", -.3, "peak ceiling in dBFS")
	dc := flags.Float64("dc-max-db", -60, "DC ceiling in dBFS")
	lufs := flags.Float64("lufs", math.NaN(), "target integrated loudness in LUFS")
	lufsTolerance := flags.Float64("lufs-tolerance", 0.5, "loudness target tolerance in LU")
	truePeak := flags.Float64("true-peak-max", math.NaN(), "maximum true peak in dBTP")
	jsonReport := flags.Bool("report", false, "write the verification report as JSON to stderr")
	if err := flags.Parse(args[1:]); err != nil || len(flags.Args()) != 0 || *bars == 0 {
		usage()
	}
	fromBar, err := cliBarOffset(*from, flags, os.Stderr)
	if err != nil {
		usage()
	}
	duration, err := time.ParseDuration(*tail)
	if err != nil {
		usage()
	}
	if duration < 0 || duration.Seconds() > render.MaxTailSeconds {
		// The same refusal render and stems give, so the two commands agree on
		// the range; --report writes it as a structured error.
		failure := tailRangeError(*tail, duration)
		fmt.Fprintf(os.Stderr, "cicada: %v\n", failure)
		if *jsonReport {
			writeAgentJSON(os.Stderr, map[string]any{"error": &renderErrorJSON{Code: "flag_out_of_range", Message: failure.Error(), Flag: failure.flag, Value: failure.value, Bound: failure.bound, Limit: failure.limit}})
		}
		exitProcess(2)
	}
	checkLUFS := false
	checkTruePeak := false
	flags.Visit(func(value *flag.Flag) {
		if value.Name == "lufs" {
			checkLUFS = true
		}
		if value.Name == "true-peak-max" {
			checkTruePeak = true
		}
	})
	report, err := render.VerifyWAV(path, render.VerifyOptions{
		SampleRate: *rate, Bits: *bits, Bars: *bars, From: fromBar, TailSec: duration.Seconds(),
		PeakMaxDB: *peak, DCMaxDB: *dc, CheckLUFS: checkLUFS, LUFSTarget: *lufs,
		LUFSTolerance: *lufsTolerance, CheckTruePeak: checkTruePeak, TruePeakMaxDBTP: *truePeak,
	})
	if *jsonReport {
		if reportErr := writeVerifyJSON(report); reportErr != nil {
			fmt.Fprintln(os.Stderr, reportErr)
			exitProcess(1)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitProcess(1)
	}
	fmt.Printf("%s: %d frames, peak %s dBFS, DC %s dBFS; true peak %s dBTP, RMS %s dBFS, integrated %s LUFS, loudness range %.2f LU, maximum momentary %s LUFS, maximum short-term %s LUFS, clipped samples %d, ceiling samples %d\n",
		path, report.Frames, formatDB(report.PeakDB), formatDB(report.DCDB), formatDB(report.TruePeakDBTP), formatDB(report.RMSDBFS),
		formatDB(report.IntegratedLUFS), report.LoudnessRange, formatDB(report.MaxMomentaryLUFS), formatDB(report.MaxShortTermLUFS), report.ClippedSamples, report.CeilingSamples)
}

func formatDB(value float64) string {
	if math.IsInf(value, -1) {
		return "-inf"
	}
	if math.IsInf(value, 1) {
		return "+inf"
	}
	return fmt.Sprintf("%.2f", value)
}

func cliBarOffset(bar int, flags *flag.FlagSet, warning io.Writer) (int, error) {
	if bar == 0 {
		provided := false
		flags.Visit(func(value *flag.Flag) {
			provided = provided || value.Name == "from"
		})
		if provided {
			fmt.Fprintln(warning, "warning: --from 0 is deprecated; use --from 1 for the first bar")
		}
		return 0, nil
	}
	if bar < 1 {
		return 0, fmt.Errorf("bar numbers start at 1")
	}
	return bar - 1, nil
}

// writeVerifyJSON writes the verify-wav report. A value the command did not
// measure is null, never zero: a check that failed before the samples were read
// (the header, the bar count) leaves every level unmeasured.
func writeVerifyJSON(report render.VerifyReport) error {
	value := func(input float64) any {
		if !report.Measured || math.IsInf(input, 0) || math.IsNaN(input) {
			return nil
		}
		return input
	}
	count := func(input int64) any {
		if !report.Measured {
			return nil
		}
		return input
	}
	header := func(input int64) any {
		if input == 0 {
			return nil
		}
		return input
	}
	data := map[string]any{
		"sample_rate":         header(int64(report.SampleRate)),
		"bars":                header(int64(report.Bars)),
		"from":                header(int64(report.From+1) * int64(min(report.SampleRate, 1))),
		"frames":              header(report.Frames),
		"sample_peak_dbfs":    value(report.PeakDB),
		"true_peak_dbtp":      value(report.TruePeakDBTP),
		"rms_dbfs":            value(report.RMSDBFS),
		"integrated_lufs":     value(report.IntegratedLUFS),
		"loudness_range_lu":   value(report.LoudnessRange),
		"max_momentary_lufs":  value(report.MaxMomentaryLUFS),
		"max_short_term_lufs": value(report.MaxShortTermLUFS),
		"dc_dbfs":             value(report.DCDB),
		"clipped_count":       count(report.ClippedSamples),
		"ceiling_count":       count(report.CeilingSamples),
	}
	encoder := json.NewEncoder(os.Stderr)
	encoder.SetIndent("", "  ")
	return encoder.Encode(data)
}

func writeJSON(v any) {
	documentWritten.Store(true)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitProcess(1)
	}
}

type eventRecord struct {
	Lane string `json:"lane,omitempty"`
	seq.Event
}

func emitEvents(score *notation.Score, trackName, patternName string) error {
	var diagnostics []notation.Diagnostic
	score, diagnostics = notation.ResolvePresets(score)
	if hasDiagnosticErrors(diagnostics) {
		return fmt.Errorf("invalid presets: %v", diagnostics)
	}
	var track *notation.Track
	var pattern *notation.Pattern
	for i := range score.Tracks {
		if score.Tracks[i].Name == trackName {
			track = &score.Tracks[i]
		}
	}
	for i := range score.Patterns {
		if score.Patterns[i].Name == patternName {
			pattern = &score.Patterns[i]
		}
	}
	if track == nil || pattern == nil {
		return fmt.Errorf("unknown track or pattern")
	}
	compiled, err := project.CompilePattern(score, *pattern, *track)
	if err != nil {
		return err
	}
	for _, attr := range pattern.Attrs {
		if _, _, feel := notation.FeelAttr(attr.Name); feel {
			// The engine plays nudge and lane swing, so the printed ticks must too.
			semantic, diagnostics := project.FromScore(score)
			if semantic == nil {
				return fmt.Errorf("pattern %s uses nudge or lane swing, which needs a valid score: %v", pattern.Name, diagnostics)
			}
			if err := project.ApplyPatternFeel(semantic, pattern.Name, compiled); err != nil {
				return err
			}
			break
		}
	}
	clock, err := seq.NewClock(48000, score.TempoMilli)
	if err != nil {
		return err
	}
	end := clock.SampleAtTick(score.MeterMap().BarTicks(0)) // one bar of the base meter
	var records []eventRecord
	var buf [128]seq.Event
	for _, cp := range compiled {
		for sample := int64(0); sample < end; sample += 4096 {
			frames := 4096
			if sample+int64(frames) > end {
				frames = int(end - sample)
			}
			n, overflow := seq.EventsInBlock(&cp.Pattern, clock, 0, 0, sample, frames, buf[:])
			if overflow {
				return fmt.Errorf("event buffer overflow")
			}
			for _, event := range buf[:n] {
				records = append(records, eventRecord{Lane: cp.Lane, Event: event})
			}
		}
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Sample != records[j].Sample {
			return records[i].Sample < records[j].Sample
		}
		return records[i].Lane < records[j].Lane
	})
	writeJSON(records)
	return nil
}
