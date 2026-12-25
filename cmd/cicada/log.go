package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"m31labs.dev/cicada/internal/runlog"
)

// logShowSchema names the document of cicada log show --json. It wraps the
// stored run line, so that it carries ok and skipped like every log document.
const logShowSchema = "cicada.log.show.v1"

const logUsage = "usage: cicada log [show <run id|last> | slow [<run id|last>] | session [<id>] | glitches | trend | path | prune | off | on] [flags]"

// logSlowUsage is the usage line of cicada log slow.
const logSlowUsage = "usage: cicada log slow [--command <name>] [<run id|last>] [--user] [--utc] [--json]"

// logKeepDays is how many days of lines cicada log prune keeps when
// --keep-days is not given.
const logKeepDays = 30

// logErrorDocument is what a cicada log view prints with --json when it fails.
type logErrorDocument struct {
	Schema  string    `json:"schema"`
	OK      bool      `json:"ok"`
	Skipped int       `json:"skipped"`
	Error   jsonError `json:"error"`
}

// logShowDocument is cicada.log.show.v1: one stored run line.
type logShowDocument struct {
	Schema  string          `json:"schema"`
	OK      bool            `json:"ok"`
	Skipped int             `json:"skipped"`
	Run     json.RawMessage `json:"run"`
}

// logPruneDocument is the store document of cicada log prune, with what the
// prune did.
type logPruneDocument struct {
	runlog.StoreDoc
	KeepDays int `json:"keep_days"`
	Kept     int `json:"kept"`
	Removed  int `json:"removed"`
}

// logFlags are the flags of cicada log.
type logFlags struct {
	asJSON, utc, user, failed bool
	since, command, by        string
	liveSession               string // --session: the live session glitches names
	last, keepDays            int
}

// logCommand reads the run log. It writes no run line itself. It returns the
// exit status: 0 when the view was printed, 1 when the store cannot be read or
// a named run, session or score does not exist, 2 for a usage error.
func logCommand(args []string, stdout, stderr io.Writer) int {
	var f logFlags
	flags := flag.NewFlagSet("log", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&f.asJSON, "json", false, "")
	flags.BoolVar(&f.utc, "utc", false, "")
	flags.BoolVar(&f.user, "user", false, "")
	flags.BoolVar(&f.failed, "failed", false, "")
	flags.StringVar(&f.since, "since", "", "")
	flags.StringVar(&f.command, "command", "", "")
	flags.StringVar(&f.by, "by", "", "")
	flags.StringVar(&f.liveSession, "session", "", "")
	flags.IntVar(&f.last, "last", 0, "")
	flags.IntVar(&f.keepDays, "keep-days", logKeepDays, "")
	f.asJSON = hasJSONFlag(args)
	// Flags may come before or after the view and its argument.
	var positional []string
	rest := args
	for {
		if err := flags.Parse(rest); err != nil {
			return logFail(stdout, stderr, f.asJSON, runlog.RunsSchema, &runlog.Error{Code: runlog.CodeUsage, Message: strings.TrimPrefix(err.Error(), "flag provided but not defined: ") + "; " + logUsage})
		}
		rest = flags.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}

	view, operands := "runs", positional
	if len(positional) > 0 {
		view, operands = positional[0], positional[1:]
	}
	schema := logSchemaOf(view)
	usage := func(message string) int {
		return logFail(stdout, stderr, f.asJSON, schema, &runlog.Error{Code: runlog.CodeUsage, Message: message})
	}
	switch view {
	case "runs", "path", "prune", "off", "on", "trend":
		if len(operands) != 0 {
			return usage(logUsage)
		}
	case "show":
		if len(operands) != 1 {
			return usage("usage: cicada log show <run id|last> [--utc] [--json]")
		}
	case "slow":
		if len(operands) > 1 {
			return usage(logSlowUsage)
		}
		if len(operands) == 1 && operands[0] != "last" && f.command != "" {
			return usage("--command picks the last run of a command, so it does not go with a run id; " + logSlowUsage)
		}
	case "session":
		if len(operands) > 1 {
			return usage("usage: cicada log session [<id>] [--since <age>] [--user] [--utc] [--json]")
		}
	case "glitches":
		if len(operands) != 0 {
			return usage("usage: cicada log glitches [--session <id>] [--user] [--utc] [--json]")
		}
	default:
		return usage(fmt.Sprintf("unknown view %q; %s", view, logUsage))
	}
	// A flag that the view does not use is a usage error, so a typo or a
	// misread view does not pass without effect.
	var misplaced []string
	flags.Visit(func(fl *flag.Flag) {
		if !logViewFlags[view][fl.Name] {
			misplaced = append(misplaced, "--"+fl.Name)
		}
	})
	if len(misplaced) > 0 {
		return usage(fmt.Sprintf("%s does not apply to cicada log %s; %s", strings.Join(misplaced, ", "), view, logUsage))
	}
	if f.last < 0 {
		return usage("--last must not be negative")
	}
	if f.keepDays < 0 {
		return usage("--keep-days must not be negative")
	}
	if f.keepDays > runlog.MaxKeepDays {
		return usage(fmt.Sprintf("--keep-days must be at most %d", runlog.MaxKeepDays))
	}
	since, err := parseSince(f.since)
	if err != nil {
		return usage(err.Error())
	}

	var o runlog.Options
	text := runlog.TextOptions{UTC: f.utc}
	home, _ := os.UserHomeDir()
	user, userErr := runlog.UserStore(o)
	project, projectErr := runlog.ResolveStore(o, "")
	// target is the store the housekeeping views act on and the single store
	// the other views read: the user store with --user, else the project's.
	target, targetErr := project, projectErr
	if f.user {
		target, targetErr = user, userErr
	}
	need := func() *runlog.Error {
		if targetErr != nil {
			return &runlog.Error{Code: runlog.CodeStoreUnreadable, Message: "cannot find the store", Err: targetErr}
		}
		return nil
	}
	if e := need(); e != nil {
		return logFail(stdout, stderr, f.asJSON, schema, e)
	}

	switch view {
	case "path":
		doc := runlog.StoreInfo(o, target)
		return logPrint(stdout, f.asJSON, doc, func() { runlog.RenderStore(stdout, doc, text) })
	case "off", "on":
		if !f.user && target.Root == "" {
			return usage(fmt.Sprintf("cicada log %s needs a project: there is no cicada.mod at or above this folder. Run it inside a project, or give --user to change the user store, which covers every store of this account", view))
		}
		if err := runlog.SetOff(target, view == "off"); err != nil {
			return logFail(stdout, stderr, f.asJSON, schema, &runlog.Error{Code: runlog.CodeStoreUnreadable, Message: "cannot change the off marker in " + target.Dir, Err: err})
		}
		doc := runlog.StoreInfo(o, target)
		return logPrint(stdout, f.asJSON, doc, func() {
			if view == "off" {
				fmt.Fprintf(stdout, "telemetry is off in %s\n", target.Dir)
			} else {
				fmt.Fprintf(stdout, "removed the off marker in %s\n", target.Dir)
			}
			if view == "on" && !doc.Enabled {
				fmt.Fprintln(stdout, "writing is still off:", offReason(doc.Reason))
			}
		})
	case "prune":
		result, err := runlog.Prune(o, target, f.keepDays)
		if err != nil {
			return logFail(stdout, stderr, f.asJSON, schema, asLogError(err))
		}
		doc := logPruneDocument{StoreDoc: runlog.StoreInfo(o, target), KeepDays: f.keepDays, Kept: result.Kept, Removed: result.Removed}
		return logPrint(stdout, f.asJSON, doc, func() {
			fmt.Fprintf(stdout, "pruned %s: kept %d %s, removed %d older than %d %s\n", target.Dir,
				result.Kept, plural(result.Kept, "line", "lines"), result.Removed, f.keepDays, plural(f.keepDays, "day", "days"))
		})
	}

	// The reading views. session reads the user store too, so a session that
	// began with "cicada new" is whole.
	stores := []runlog.Store{target}
	if (view == "session" || view == "glitches") && !f.user && userErr == nil {
		stores = append(stores, user)
	}
	if view == "glitches" {
		// A loose score's live session goes to the user store, so both are read.
		live, err := runlog.ReadLive(stores...)
		if err != nil {
			return logFail(stdout, stderr, f.asJSON, schema, asLogError(err))
		}
		doc, err := runlog.Glitches(live, runlog.GlitchQuery{Session: f.liveSession})
		if err != nil {
			return logFail(stdout, stderr, f.asJSON, schema, asLogError(err))
		}
		return logPrint(stdout, f.asJSON, doc, func() { runlog.RenderGlitches(stdout, doc, text) })
	}
	log, err := runlog.Read(stores...)
	if err != nil {
		return logFail(stdout, stderr, f.asJSON, schema, asLogError(err))
	}
	switch view {
	case "runs":
		doc := runlog.Runs(log, runlog.RunsQuery{Command: f.command, Failed: f.failed, Last: f.last, Since: since})
		return logPrint(stdout, f.asJSON, doc, func() { runlog.RenderRuns(stdout, doc, text) })
	case "show":
		entry, err := runlog.Show(log, operands[0])
		if err != nil {
			return logFail(stdout, stderr, f.asJSON, schema, asLogError(err))
		}
		doc := logShowDocument{Schema: logShowSchema, OK: true, Skipped: log.Skipped, Run: entry.Raw}
		return logPrint(stdout, f.asJSON, doc, func() { runlog.RenderShow(stdout, entry, text) })
	case "slow":
		query := runlog.SlowQuery{Command: f.command}
		if len(operands) == 1 && operands[0] != "last" {
			query.Run = operands[0]
		}
		doc, err := runlog.Slow(log, query)
		if err != nil {
			return logFail(stdout, stderr, f.asJSON, schema, asLogError(err))
		}
		doc.LanesNote = lanesNoteOf(log, doc)
		return logPrint(stdout, f.asJSON, doc, func() { runlog.RenderSlow(stdout, doc, text) })
	case "session":
		id := ""
		if len(operands) == 1 {
			id = operands[0]
		}
		doc, err := runlog.Session(log, runlog.SessionQuery{ID: id, Since: since, Home: home})
		if err != nil {
			return logFail(stdout, stderr, f.asJSON, schema, asLogError(err))
		}
		return logPrint(stdout, f.asJSON, doc, func() { runlog.RenderSession(stdout, doc, text) })
	default: // trend
		doc, err := runlog.Trend(log, runlog.TrendQuery{Command: f.command, By: f.by, Since: since, UTC: f.utc})
		if err != nil {
			return logFail(stdout, stderr, f.asJSON, schema, asLogError(err))
		}
		return logPrint(stdout, f.asJSON, doc, func() { runlog.RenderTrend(stdout, doc, text) })
	}
}

// logViewFlags are the flags each view accepts.
var logViewFlags = map[string]map[string]bool{
	"runs":     {"json": true, "utc": true, "user": true, "command": true, "failed": true, "last": true, "since": true},
	"show":     {"json": true, "utc": true, "user": true},
	"slow":     {"json": true, "utc": true, "user": true, "command": true},
	"session":  {"json": true, "utc": true, "user": true, "since": true},
	"glitches": {"json": true, "utc": true, "user": true, "session": true},
	"trend":    {"json": true, "utc": true, "user": true, "command": true, "by": true, "since": true},
	"path":     {"json": true, "user": true},
	"off":      {"json": true, "user": true},
	"on":       {"json": true, "user": true},
	"prune":    {"json": true, "user": true, "keep-days": true},
}

// logSchemaOf is the schema of the document a view prints.
func logSchemaOf(view string) string {
	switch view {
	case "show":
		return logShowSchema
	case "slow":
		return runlog.SlowSchema
	case "session":
		return runlog.SessionSchema
	case "glitches":
		return runlog.GlitchesSchema
	case "trend":
		return runlog.TrendSchema
	case "path", "prune", "off", "on":
		return runlog.StoreSchema
	}
	return runlog.RunsSchema
}

// logPrint prints a view as JSON or as text, and returns 0.
func logPrint(stdout io.Writer, asJSON bool, doc any, text func()) int {
	if asJSON {
		if err := writeAgentJSON(stdout, doc); err != nil {
			return 1
		}
		return 0
	}
	text()
	return 0
}

// logFail prints a refusal and returns its exit status. With --json it is one
// document with error.code; the message goes to standard error either way.
func logFail(stdout, stderr io.Writer, asJSON bool, schema string, e *runlog.Error) int {
	message := e.Message
	if e.Err != nil {
		message += ": " + e.Err.Error()
	}
	fmt.Fprintf(stderr, "cicada log: %s\n", message)
	if asJSON {
		_ = writeAgentJSON(stdout, logErrorDocument{Schema: schema, Error: jsonError{Code: e.Code, Message: message}})
	}
	return e.Exit()
}

// asLogError turns any error into a *runlog.Error, with store_unreadable for
// one the library did not classify.
func asLogError(err error) *runlog.Error {
	var e *runlog.Error
	if errors.As(err, &e) {
		return e
	}
	return &runlog.Error{Code: runlog.CodeStoreUnreadable, Message: "cannot read the store", Err: err}
}

func offReason(reason string) string {
	switch reason {
	case runlog.ReasonEnv:
		return "CICADA_TELEMETRY is off, 0 or false"
	case runlog.ReasonUserMarker:
		return "the user store has an off marker"
	case runlog.ReasonMarker:
		return "this store has an off marker"
	}
	return reason
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// parseSince reads --since: a Go duration such as 36h or 90m, or a whole
// number of days or weeks written 7d or 2w. Empty means no limit.
func parseSince(text string) (time.Duration, error) {
	if text == "" {
		return 0, nil
	}
	bad := fmt.Errorf("--since %q is not a duration; write 36h, 90m, 7d or 2w", text)
	unit := time.Duration(0)
	number := text
	switch {
	case strings.HasSuffix(text, "d"):
		unit, number = 24*time.Hour, strings.TrimSuffix(text, "d")
	case strings.HasSuffix(text, "w"):
		unit, number = 7*24*time.Hour, strings.TrimSuffix(text, "w")
	}
	if unit != 0 {
		n, err := strconv.Atoi(number)
		if err != nil || n <= 0 || int64(n) > math.MaxInt64/int64(unit) {
			return 0, bad
		}
		return time.Duration(n) * unit, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil || d <= 0 {
		return 0, bad
	}
	return d, nil
}

// lanesNoteOf says why a render or stems run has no lane timings. It is empty
// for every other command. A render whose arguments ask for one lane (no
// --jobs, or --jobs 1) says that it ran on one lane; any other render says
// that none were recorded.
func lanesNoteOf(log *runlog.Log, doc runlog.SlowDoc) string {
	if doc.Lanes != nil || (doc.Run.Command != "render" && doc.Run.Command != "stems") {
		return ""
	}
	var line runlog.Line
	if entry, err := runlog.Show(log, doc.Run.ID); err == nil {
		line = entry.Line
	}
	if use := line.LaneUse; use != nil {
		// The render knows how many lanes it used and why it stayed serial.
		if use.Lanes >= 2 {
			return "no lane timings were recorded for this render"
		}
		if why, ok := serialReasonText[use.SerialReason]; ok {
			return "this render ran on one lane (" + why + "), so it has no lane timings"
		}
		return "this render ran on one lane, so it has no lane timings"
	}
	// An older run line: guess from the arguments.
	if runAskedForOneLane(line.Args) {
		return "this render ran on one lane, so it has no lane timings"
	}
	return "no lane timings were recorded for this render"
}

// serialReasonText says in words why a render stayed on one lane, by the
// serial_reason code of the render document. "jobs" needs no words: one lane
// was asked for.
var serialReasonText = map[string]string{
	"one_track":                "one track",
	"graph_lfo":                "a graph LFO keeps the render serial",
	"track_external_sidechain": "an external sidechain depends on track order",
	"pre_align_bus_send":       "a bus send needs samples before track alignment",
	"parallel_disabled":        "this build has no parallel renderer",
	"replay":                   "it replayed a stored mix",
}

// runAskedForOneLane reports whether the arguments of a render leave --jobs
// out or set it to 1.
func runAskedForOneLane(args []string) bool {
	for i, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		if name != "--jobs" && name != "-jobs" {
			continue
		}
		if !hasValue && i+1 < len(args) {
			value = args[i+1]
		}
		return value == "1"
	}
	return true
}
