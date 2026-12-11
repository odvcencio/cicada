package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/scoreaudition"
	"m31labs.dev/cicada/host/scoretheory"
	"m31labs.dev/cicada/internal/runlog"
	"m31labs.dev/cicada/internal/wavmeter"
)

// This file connects the commands to internal/runlog, the run log that
// docs/manual/telemetry.md describes. Telemetry only records: nothing here
// changes what a command prints, the status it exits with, or its audio.

// noRunLine lists the commands that write no run line: the reader itself, the
// language server, and the long-running processes whose calls or sessions are
// recorded another way (mcp writes one run per tool call).
var noRunLine = map[string]bool{"log": true, "lsp": true, "mcp": true, "studio": true, "play": true}

// twoWordCommands are commands whose first argument names the action, so the
// run line says "asset add" and not "asset".
var twoWordCommands = map[string]bool{"asset": true, "lib": true, "gen": true, "plugin": true, "clip": true}

// runStart is when the process began its run, for the offsets of stage spans.
var runStart = time.Now()

// scoreRecorded is true once the run has its score, so the first score a
// command reads names it.
var scoreRecorded atomic.Bool

// documentWritten is true once a command has written a --json document to
// standard output, so the panic handler never writes a second one.
var documentWritten atomic.Bool

// forcedPanic is a seam for tests: when set, inspectSources calls it, so a
// test can make a command panic after it has read its score.
var forcedPanic func()

// runLogOptions are the inputs the run log reads. They are the real ones; a
// test replaces them to make the log's file fail or block.
var runLogOptions runlog.Options

// forcedPanicAfterWrite is a seam for tests: when set, writeAgentJSON calls it
// once a document is written, so a test can make a command panic after its
// document is out.
var forcedPanicAfterWrite func()

// beginRunLog starts the run for this process, unless the command is one that
// writes no run line. args is os.Args before any flag is taken out of it.
func beginRunLog(args []string) {
	runStart = time.Now()
	scoreRecorded.Store(false)
	if len(args) > 1 && noRunLine[args[1]] {
		return
	}
	// The run keeps a cleaned copy of the command line (see cleanRunArgs).
	clean := cleanRunArgs(args, userHome())
	run := runlog.BeginWith(runLogOptions, clean, "cli")
	switch {
	case len(args) > 1 && isVersionFlag(args[1]):
		run.SetCommand("version")
	case len(args) > 2 && twoWordCommands[args[1]] && subCommands[args[1]][args[2]]:
		run.SetCommand(args[1] + " " + args[2])
	}
	if !runlog.EnvOff(runLogOptions) {
		run.RecordStages()
	}
	runlog.SetCurrent(run)
}

// finishMain is deferred first in main. It turns a panic into the crash
// report and, when nothing panicked, ends the run with status 0.
func finishMain() {
	if v := recover(); v != nil {
		handlePanic(v)
	}
	printTimingTable()
	takeExit()
	runlog.Current().Finish(0)
}

// handlePanic reports a panic that reached main: the panic and its stack go
// to standard error and to a crash file, a --json command prints one error
// document with the code internal_error, and the process exits with status 1.
// The run line and the crash file name the home folder as ~, and the line
// keeps at most panicValueBytes of the panic's text.
//
// When GOTRACEBACK asks for more than the default (all, system or crash), the
// handler writes the crash file and the line and then panics again with the
// original value, so Go's own handling (the full traceback, a core dump) applies.
func handlePanic(v any) {
	stack := debug.Stack()
	home := userHome()
	message := hideHome(fmt.Sprint(v), home)
	text := fmt.Sprintf("panic: %s\n\n%s", message, hideHome(string(stack), home))
	repanic := tracebackWantsGo(os.Getenv("GOTRACEBACK"))
	if !repanic {
		fmt.Fprintf(os.Stderr, "cicada: %s", text)
	}
	run := runlog.Current()
	run.WriteCrash(text)
	run.SetPanic(capBytes(message, panicValueBytes), stackFrames(stack), "")
	run.SetErrorCode("internal_error")
	// With GOTRACEBACK set for Go's own handling, no document is printed: the
	// output and the exit status are what Go gives a panic.
	if !repanic && len(os.Args) > 1 && hasJSONFlag(os.Args[2:]) && !documentWritten.Load() {
		if doc := panicDocument(os.Args[1], os.Args[2:], capBytes(message, panicValueBytes)); doc != nil {
			_ = writeAgentJSON(os.Stdout, doc)
		}
	}
	if repanic {
		takeExit()
		runlog.Current().Finish(2)
		panic(v)
	}
	exitProcess(1)
}

// panicValueBytes is the longest panic text a run line keeps.
const panicValueBytes = 512

// capBytes cuts text to at most n bytes, at a character boundary.
func capBytes(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return strings.ToValidUTF8(text[:n], "")
}

// tracebackWantsGo reports whether GOTRACEBACK asks Go for a fuller traceback
// than the default: all, system or crash, or their numbers 2, 3 and 4.
func tracebackWantsGo(setting string) bool {
	switch setting {
	case "all", "system", "crash", "2", "3", "4":
		return true
	}
	return false
}

// stackFrames lists the function names in a goroutine stack as
// debug.Stack prints it, without the frames of the panic machinery.
func stackFrames(stack []byte) []string {
	var frames []string
	for _, line := range strings.Split(string(stack), "\n") {
		if line == "" || line[0] == '\t' || strings.HasPrefix(line, "goroutine ") || strings.HasPrefix(line, "created by ") {
			continue
		}
		open := strings.LastIndex(line, "(")
		if open <= 0 {
			continue
		}
		name := line[:open]
		if name == "panic" || strings.HasPrefix(name, "runtime/debug.") || strings.HasPrefix(name, "runtime.") && strings.Contains(name, "panic") ||
			name == "main.handlePanic" || name == "main.finishMain" {
			continue
		}
		frames = append(frames, name)
	}
	return frames
}

// panicErrorDocument is the document of a --json command that has no richer
// error shape of its own.
type panicErrorDocument struct {
	Schema string    `json:"schema"`
	OK     bool      `json:"ok"`
	Error  jsonError `json:"error"`
}

// panicDocument builds the one document a --json command prints when it
// panics: the command's own schema, ok false, and error internal_error. check,
// render, stems, apply, theory and audition keep the keys their documents
// promise; the others use panicErrorDocument.
func panicDocument(command string, args []string, message string) any {
	failure := jsonError{Code: "internal_error", Message: "internal error: " + message}
	switch command {
	case "check":
		profile := profileDesktop
		if options, _, err := parseCheckArgs(args); err == nil {
			profile = options.profile
		}
		return checkDocument{Schema: checkSchema, Profile: profile, Scores: []checkScoreReport{}, Error: &failure}
	case "render", "stems":
		document := renderDocument{Schema: renderSchema, Command: command, Outputs: []renderOutputJSON{}, Error: &renderErrorJSON{Code: failure.Code, Message: failure.Message}}
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			document.Score = jsonPath(args[0])
		}
		return document
	case "apply":
		document := applyDocument{Schema: applySchema, Intents: []applyIntentJSON{}, Error: &applyErrorJSON{Code: failure.Code, Message: failure.Message}}
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			document.Score = jsonPath(args[0])
		}
		return document
	case "theory":
		return theoryErrorDocument{Schema: panicSchemaFor("theory", args), OK: false, Error: &failure}
	case "audition":
		return auditionErrorDocument{Schema: scoreaudition.Schema, Format: scoreaudition.FormatVersion, Error: auditionErrorJSON{Code: failure.Code, Message: failure.Message}}
	}
	schema := panicSchemaFor(command, args)
	if schema == "" {
		return nil
	}
	return panicErrorDocument{Schema: schema, Error: failure}
}

// panicSchemaFor is the schema of the document a --json command prints,
// taken from where the command keeps it. A variant has its own: styles
// --recall, theory --timelines and --codes, intents --index and the others
// below. It is "" for a command whose output has no schema.
func panicSchemaFor(command string, args []string) string {
	has := func(flag string) bool {
		for _, arg := range args {
			if arg == flag || strings.HasPrefix(arg, flag+"=") {
				return true
			}
		}
		return false
	}
	switch command {
	case "agents":
		return agentsSchema
	case "new":
		return newSchema
	case "intents":
		if has("--index") {
			return intentsIndexSchema
		}
		return intentsSchema
	case "diagnostics":
		return diagnosticsSchema
	case "version", "--version", "-version":
		return versionSchema
	case "params":
		if has("--index") {
			return paramsIndexSchema
		}
		return paramsSchema
	case "explain":
		if has("--probe") {
			return probeSchema
		}
		return explainSchema
	case "song":
		return songSchema
	case "styles":
		if has("--recall") {
			return stylesRecallSchema
		}
		return stylesSchema
	case "plugin":
		return pluginSchema
	case "help":
		return helpSchema
	case "asset":
		return assetAddSchema
	case "clip":
		return clipNormalizeSchema
	case "gen":
		return genRhythmSchema
	case "lib":
		return librarySchema
	case "measure":
		return wavmeter.Schema
	case "theory":
		switch {
		case has("--timelines"):
			return scoretheory.TimelinesSchema
		case has("--codes"):
			return scoretheory.CodesSchema
		}
		return scoretheory.Schema
	case "prove":
		return proveSchema
	case "log":
		view := ""
		for _, arg := range args {
			if !strings.HasPrefix(arg, "-") {
				view = arg
				break
			}
		}
		return logSchemaOf(view)
	}
	return ""
}

// mcpRun is the run of one MCP tool call.
type mcpRun struct {
	run  *runlog.Run
	done bool
}

// beginMCPRun starts the run of one tool call, with via "mcp" and the tool's
// name as the command. The tool's arguments are not recorded, because they
// can hold score text and intents.
func beginMCPRun(tool string) *mcpRun {
	runStart = time.Now()
	scoreRecorded.Store(false)
	run := runlog.BeginWith(runLogOptions, []string{"cicada", tool}, "mcp")
	if !runlog.EnvOff(runLogOptions) {
		run.RecordStages()
	}
	runlog.SetCurrent(run)
	return &mcpRun{run: run}
}

// end finishes the run once the tool has its document. A document that is an
// error gives exit 1 and its error.code.
func (m *mcpRun) end(document []byte, isError bool) {
	if m.done {
		return
	}
	m.done = true
	exit := 0
	if isError {
		exit = 1
		var failure struct {
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(document, &failure) == nil && failure.Error != nil {
			m.run.SetErrorCode(failure.Error.Code)
		}
	}
	m.run.Finish(exit)
	runlog.SetCurrent(nil)
}

// abandon is deferred by mcpCall. When the tool panicked before end ran, it
// records the run as an internal error.
func (m *mcpRun) abandon() {
	if m.done {
		return
	}
	m.run.SetErrorCode("internal_error")
	m.done = true
	m.run.Finish(1)
	runlog.SetCurrent(nil)
}

// recordScore names the run's score the first time a command reads one. The
// revision is the SHA-256 of the entry file, as edits.Revision computes it;
// it is hashed here so that the revision counters of the benchmark builds
// count what the command itself hashes.
func recordScore(path string, source []byte) {
	run := runlog.Current()
	if run == nil || scoreRecorded.Swap(true) {
		return
	}
	sum := sha256.Sum256(source)
	run.SetScore(path, hex.EncodeToString(sum[:]))
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// recordErrorCode sets the run's error code from a document's error.code.
func recordErrorCode(code string) { runlog.Current().SetErrorCode(code) }

// recordCheckResult records the result of cicada check.
func recordCheckResult(valid bool, errorCount, warnings int) {
	runlog.Current().SetResult("check", &valid, map[string]any{"valid": valid, "errors": errorCount, "warnings": warnings, "summary": checkSummary(valid, errorCount, warnings)})
}

// checkSummary is the one line cicada log prints for a check: valid, or the
// counts that the check document prints.
func checkSummary(valid bool, errorCount, warnings int) string {
	var parts []string
	if valid {
		parts = append(parts, "valid")
	} else {
		parts = append(parts, fmt.Sprintf("%d %s", errorCount, plural(errorCount, "error", "errors")))
	}
	if warnings > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", warnings, plural(warnings, "warning", "warnings")))
	}
	return strings.Join(parts, ", ")
}

// recordCheckFailure records a check that could not check its scores: a usage
// error, or a project that cannot be read. The gate did not hold.
func recordCheckFailure(code string, errorCount int) {
	recordErrorCode(code)
	valid := false
	summary := checkSummary(false, errorCount, 0)
	if errorCount == 0 {
		summary = "refused: " + code
	}
	runlog.Current().SetResult("check", &valid, map[string]any{"valid": false, "errors": errorCount, "warnings": 0, "summary": summary})
}

// recordTheoryResult records the result of cicada theory: the gate holds when
// no finding is a warning.
func recordTheoryResult(report *scoretheory.Report) {
	warn, info := 0, 0
	var codes, warnCodes []string
	seen, seenWarn := map[string]bool{}, map[string]bool{}
	for _, f := range report.Findings {
		switch f.Severity {
		case scoretheory.SeverityWarn:
			warn++
		case scoretheory.SeverityInfo:
			info++
		}
		if f.Severity == scoretheory.SeverityWarn && !seenWarn[f.Code] && len(warnCodes) < 3 {
			seenWarn[f.Code] = true
			warnCodes = append(warnCodes, f.Code)
		}
		if !seen[f.Code] && len(codes) < 5 {
			seen[f.Code] = true
			codes = append(codes, f.Code)
		}
	}
	passed := warn == 0
	if codes == nil {
		codes = []string{}
	}
	summary := fmt.Sprintf("%d warn, %d info", warn, info)
	if warn > 0 {
		summary = fmt.Sprintf("%d warn: %s", warn, strings.Join(warnCodes, ", "))
	}
	runlog.Current().SetResult("theory", &passed, map[string]any{"warn": warn, "info": info, "codes": codes, "summary": summary})
}

// recordTheoryUnreadable records a theory run whose score could not be read,
// as check records one: the gate did not hold.
func recordTheoryUnreadable() {
	passed := false
	runlog.Current().SetResult("theory", &passed, map[string]any{"summary": "score could not be read"})
}

// recordAuditionResult records the result of cicada audition, which has no
// gate.
func recordAuditionResult(report scoreaudition.Report) {
	var keyAgrees any
	if report.KeyReading != nil {
		keyAgrees = report.KeyReading.Agrees
	}
	masked := 0
	for _, track := range report.Tracks {
		if track.Masked {
			masked++
		}
	}
	warn := 0
	for _, advice := range report.Advice {
		if advice.Severity == "warn" {
			warn++
		}
	}
	key := "no key reading"
	if agrees, ok := keyAgrees.(bool); ok {
		key = "key disagrees"
		if agrees {
			key = "key agrees"
		}
	}
	summary := fmt.Sprintf("%s, %d masked %s", key, masked, plural(masked, "track", "tracks"))
	runlog.Current().SetResult("", nil, map[string]any{"key_agrees": keyAgrees, "masked_tracks": masked, "advice_warn": warn, "summary": summary})
}

// recordRenderResult records the result of cicada render or stems from the
// document the command prints. The gate holds when the command succeeded and,
// when a loudness or true-peak target was set, the target was met.
func recordRenderResult(document renderDocument) {
	run := runlog.Current()
	if run == nil {
		return
	}
	var frames int64
	var seconds float64
	for _, output := range document.Outputs {
		frames = max(frames, output.Frames)
		seconds = max(seconds, output.DurationSeconds)
	}
	passed := document.OK
	var passes, targetLUFS, integrated, targetMet any
	if len(document.Outputs) > 0 {
		passes = 1
	}
	if levels := document.Levels; levels != nil && levels.IntegratedLUFS != nil {
		integrated = *levels.IntegratedLUFS
	}
	if loudness := document.Loudness; loudness != nil {
		passes, targetLUFS, targetMet = loudness.Passes, loudness.TargetLUFS, loudness.TargetMet
		integrated = nil
		if loudness.IntegratedLUFS != nil {
			integrated = *loudness.IntegratedLUFS
		}
		passed = passed && loudness.TargetMet
	}
	if peak := document.TruePeak; peak != nil {
		passes, targetMet = peak.Passes, peak.Met
		passed = passed && peak.Met
	}
	warnings := []string{}
	for _, warning := range document.Warnings {
		warnings = append(warnings, warning.Code)
	}
	run.SetResult(document.Command, &passed, map[string]any{
		"outputs": len(document.Outputs), "frames": frames, "audio_seconds": seconds, "passes": passes,
		"target_lufs": targetLUFS, "integrated_lufs": integrated, "target_met": targetMet, "warnings": warnings,
		"summary": renderSummary(document),
	})
}

// renderSummary is the one line cicada log prints for a render or stems run,
// from the numbers the command's document prints: the loudness and whether
// its target was met, the passes, or the outputs and their length.
func renderSummary(document renderDocument) string {
	passes := func(n int) string { return fmt.Sprintf("%d %s", n, plural(n, "pass", "passes")) }
	switch loudness := document.Loudness; {
	case loudness != nil:
		level := "no level"
		if loudness.IntegratedLUFS != nil {
			level = fmt.Sprintf("%.1f LUFS", *loudness.IntegratedLUFS)
		}
		if loudness.TargetMet {
			return fmt.Sprintf("%s, target met, %s", level, passes(loudness.Passes))
		}
		return fmt.Sprintf("%s, target %g missed", level, loudness.TargetLUFS)
	case document.TruePeak != nil:
		peak := document.TruePeak
		if peak.Met {
			return fmt.Sprintf("true peak under %g dBTP, %s", peak.MaxDBTP, passes(peak.Passes))
		}
		return fmt.Sprintf("true peak ceiling %g dBTP missed", peak.MaxDBTP)
	}
	var seconds float64
	for _, output := range document.Outputs {
		seconds = max(seconds, output.DurationSeconds)
	}
	n := len(document.Outputs)
	return fmt.Sprintf("%d %s, %.1f s", n, plural(n, "output", "outputs"), seconds)
}

// recordRenderText records the gate of a render or stems run in text mode,
// where no document is built: the gate holds when the command succeeded.
func recordRenderText(command string, err error) {
	run := runlog.Current()
	if run == nil {
		return
	}
	passed := err == nil
	if err != nil {
		run.SetErrorCode(renderErrorCode(err))
	}
	run.SetResult(command, &passed, nil)
}

// renderErrorCode is the code renderErrorFor gives err, without building the
// remedy that renderErrorFor adds.
func renderErrorCode(err error) string {
	var shortfall *loudnessShortfallError
	if errors.As(err, &shortfall) {
		return shortfall.reason
	}
	var failure *renderFailure
	if errors.As(err, &failure) {
		return failure.reason
	}
	return renderErrorFor(err, "", scoreInspection{}).Code
}

// applyErrorCode is the code applyResultDocument gives err.
func applyErrorCode(err error) string {
	code := "intent_refused"
	var stage *applyFailure
	if errors.As(err, &stage) {
		code = stage.stage
	}
	return code
}

// recordApplyResult records what one apply, undo or redo did: the score and
// its revision before, the revision after a write, the error code and the
// result.
func recordApplyResult(result applyResult, err error) {
	run := runlog.Current()
	if run == nil {
		return
	}
	if result.path != "" {
		run.SetScore(result.path, result.revisionBefore)
	}
	if result.written && result.revisionAfter != "" {
		run.SetRevisionAfter(result.revisionAfter)
	}
	refused := []map[string]any{}
	if err != nil {
		run.SetErrorCode(applyErrorCode(err))
		var located *edits.IntentError
		if errors.As(err, &located) {
			refused = append(refused, map[string]any{"index": located.Index, "kind": located.Kind})
		}
	}
	passed := err == nil
	run.SetResult("apply", &passed, map[string]any{
		"written": result.written, "changed": result.revisionAfter != "" && !result.unchanged,
		"intents": len(result.intents), "refused": refused,
		"summary": applySummary(result, err),
	})
}

// applySummary is the one line cicada log prints for an apply, undo or redo:
// the new revision and what was written, what was only previewed, or the
// intent that was refused and why.
func applySummary(result applyResult, err error) string {
	n := len(result.intents)
	counted := fmt.Sprintf("%d %s", n, plural(n, "intent", "intents"))
	switch {
	case err != nil:
		var located *edits.IntentError
		if errors.As(err, &located) {
			return fmt.Sprintf("refused intents[%d] (%s): %s", located.Index, located.Kind, applyErrorCode(err))
		}
		return "refused: " + applyErrorCode(err)
	case result.written && result.revisionAfter != "":
		return fmt.Sprintf("-> %s, %s written", shortRevision(result.revisionAfter), counted)
	case result.written:
		return counted + " written"
	}
	return "previewed " + counted
}

// shortRevision is the first 8 characters of a revision, as the run views
// show it.
func shortRevision(revision string) string {
	if len(revision) > 8 {
		return revision[:8]
	}
	return revision
}
