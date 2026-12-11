package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	edits "m31labs.dev/cicada/edit"
	"m31labs.dev/cicada/host/scoretheory"
	"m31labs.dev/cicada/internal/stagetime"
	"m31labs.dev/cicada/internal/styles"
)

const theoryUsage = `usage: cicada theory <score.cicada> [--profile loop|voices|modal|none] [--style <id>]
           [--timeline <track>/<lane>=<timeline>] [--role <pattern>=timeline|ostinato|pedal|fill|free]
           [--scene-key <scene>=<root>-<scale>] [--bass <track>] [--from <bar>] [--bars <n>]
           [--fix-plan] [--fail-on warn|info] [--json]
       cicada theory --timelines [--json]
       cicada theory --codes [--json]`

// theoryErrorDocument is what every --json path prints when the command fails.
type theoryErrorDocument struct {
	Schema string     `json:"schema"`
	OK     bool       `json:"ok"`
	Error  *jsonError `json:"error"`
}

type theoryTimelinesDocument struct {
	Schema    string                      `json:"schema"`
	OK        bool                        `json:"ok"`
	Timelines []scoretheory.TimelineEntry `json:"timelines"`
}

type theoryCodesDocument struct {
	Schema string                 `json:"schema"`
	OK     bool                   `json:"ok"`
	Codes  []scoretheory.CodeInfo `json:"codes"`
}

// theoryArgs is what the command line asked for.
type theoryArgs struct {
	path                 string
	asJSON, fixPlan      bool
	listTimelines, codes bool
	options              scoretheory.Options
	otherFlags           bool // any flag besides --json, --timelines and --codes
}

// theoryCommand reads a score as music theory, with no audio render, or lists
// the table of named timelines or of finding codes. It returns 0 when a
// report was printed, 1 when the score could not be read or has errors, 2 on
// a usage error or an unknown name, and 3 when a report was printed and
// --fail-on was reached.
func theoryCommand(args []string, stdout, stderr io.Writer) int {
	// One early pass finds --json and the listing forms, so every usage error
	// below prints the schema of the form it belongs to.
	asJSON, listTimelines, listCodes := false, false, false
	for _, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		on := !hasValue
		if hasValue {
			parsed, err := strconv.ParseBool(value)
			on = err == nil && parsed
		}
		switch name {
		case "--json":
			asJSON = on
		case "--timelines":
			listTimelines = on
		case "--codes":
			listCodes = on
		}
	}
	schema := scoretheory.Schema
	switch {
	case listTimelines && !listCodes:
		schema = scoretheory.TimelinesSchema
	case listCodes && !listTimelines:
		schema = scoretheory.CodesSchema
	}
	fail := func(code, message string, exit int) int {
		recordErrorCode(code)
		if asJSON {
			_ = writeAgentJSON(stdout, theoryErrorDocument{Schema: schema, OK: false, Error: &jsonError{Code: code, Message: message}})
		}
		fmt.Fprintln(stderr, message)
		if code == "usage" {
			fmt.Fprintln(stderr, theoryUsage)
		}
		return exit
	}

	parsed, err := parseTheoryArgs(args)
	if err != nil {
		code, message := "usage", err.Error()
		if oe, ok := err.(*scoretheory.OptionError); ok {
			code = oe.Code
		}
		return fail(code, message, 2)
	}
	asJSON = parsed.asJSON
	if parsed.listTimelines || parsed.codes {
		return theoryListing(stdout, parsed)
	}
	if parsed.path == "" {
		return fail("usage", "theory needs a score", 2)
	}
	if err := scoretheory.ValidateOptions(parsed.options); err != nil {
		return fail(optionCode(err), err.Error(), 2)
	}
	if id := parsed.options.Style; id != "" {
		if _, ok := styles.Style(id); !ok {
			return fail("unknown_style", fmt.Sprintf("no style card is named %s", id), 2)
		}
		// The reading applies the card's theory block: its profile unless
		// --profile was given, and its timelines, declared with from "style".
	}

	inspection, err := inspectScore(parsed.path)
	if err != nil {
		recordTheoryUnreadable()
		return fail("unreadable_score", err.Error(), 1)
	}
	failed := false
	for _, d := range inspection.diagnostics {
		if d.Position.File == "" {
			d.Position.File = parsed.path
		}
		fmt.Fprintln(stderr, d.Error())
		failed = failed || d.Severity == "error"
	}
	if failed || inspection.semantic == nil {
		recordTheoryUnreadable()
		return fail("invalid_score", fmt.Sprintf("%s has errors", parsed.path), 1)
	}
	endRead := stagetime.Start("theory.read")
	report, err := scoretheory.ReadProject(inspection.score, inspection.semantic, parsed.options)
	endRead()
	if err != nil {
		if oe, ok := err.(*scoretheory.OptionError); ok {
			return fail(oe.Code, oe.Message, 2)
		}
		recordTheoryUnreadable()
		return fail("unreadable_score", err.Error(), 1)
	}
	source := inspection.source
	if source == nil {
		source, _ = os.ReadFile(parsed.path)
	}
	report.Score.Path = jsonPath(parsed.path)
	report.Score.Revision = edits.Revision(source)
	recordTheoryResult(report)

	switch {
	case parsed.fixPlan:
		if err := report.WriteFixPlan(stdout); err != nil {
			return fail("unreadable_score", err.Error(), 1)
		}
	case parsed.asJSON:
		if err := writeAgentJSON(stdout, report); err != nil {
			return fail("unreadable_score", err.Error(), 1)
		}
	default:
		report.WriteText(stdout)
	}
	if parsed.options.FailOn != "" && report.HasSeverity(parsed.options.FailOn) {
		return 3
	}
	return 0
}

func optionCode(err error) string {
	if oe, ok := err.(*scoretheory.OptionError); ok {
		return oe.Code
	}
	return "usage"
}

// parseTheoryArgs reads the command line. A value flag takes the text after
// "=" or the next argument, which must not itself be a flag; a switch takes
// no value, or true or false after "=".
func parseTheoryArgs(args []string) (theoryArgs, error) {
	var out theoryArgs
	usage := func(format string, a ...any) error { return fmt.Errorf(format, a...) }
	roles := map[string]string{}
	sceneKeys := map[string]scoretheory.KeySpec{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			if out.path != "" {
				return out, usage("theory takes one score")
			}
			out.path = arg
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--json", "--fix-plan", "--timelines", "--codes":
			on := true
			if hasValue {
				parsed, err := strconv.ParseBool(value)
				if err != nil {
					return out, usage("%s takes no value, or true or false", name)
				}
				on = parsed
			}
			switch name {
			case "--json":
				out.asJSON = on
			case "--fix-plan":
				out.fixPlan = on
				out.otherFlags = out.otherFlags || on
			case "--timelines":
				out.listTimelines = on
			case "--codes":
				out.codes = on
			}
		case "--profile", "--style", "--timeline", "--role", "--scene-key", "--bass", "--from", "--bars", "--fail-on":
			if !hasValue {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return out, usage("%s needs a value", name)
				}
				i++
				value = args[i]
			}
			if value == "" {
				return out, usage("%s needs a value", name)
			}
			out.otherFlags = true
			switch name {
			case "--profile":
				out.options.Profile = value
			case "--style":
				out.options.Style = value
			case "--bass":
				out.options.Bass = value
			case "--fail-on":
				out.options.FailOn = value
			case "--from", "--bars":
				n, err := strconv.Atoi(value)
				if err != nil || n < 0 || name == "--from" && n < 1 {
					if name == "--from" {
						return out, usage("--from must be a whole bar number from 1")
					}
					return out, usage("--bars must be a whole number of bars, 0 or more")
				}
				if name == "--from" {
					out.options.From = n
				} else {
					out.options.Bars = n
				}
			case "--timeline":
				left, timeline, ok := strings.Cut(value, "=")
				track, lane, ok2 := strings.Cut(left, "/")
				if !ok || !ok2 || track == "" || lane == "" || timeline == "" {
					return out, usage("--timeline needs <track>/<lane>=<timeline>, such as clave/rs=son-clave-3-2")
				}
				out.options.Timelines = append(out.options.Timelines, scoretheory.TimelineDecl{Track: track, Lane: lane, Timeline: timeline, From: scoretheory.FromFlag})
			case "--role":
				pattern, role, ok := strings.Cut(value, "=")
				if !ok || pattern == "" || role == "" {
					return out, usage("--role needs <pattern>=timeline|ostinato|pedal|fill|free")
				}
				if _, dup := roles[pattern]; dup {
					return out, usage("--role is given twice for pattern %s", pattern)
				}
				roles[pattern] = role
			case "--scene-key":
				scene, key, ok := strings.Cut(value, "=")
				spec, good := scoretheory.ParseKeySpec(key)
				if !ok || scene == "" || !good {
					return out, &scoretheory.OptionError{Code: "bad_key", Message: "--scene-key needs <scene>=<root>-<scale>, such as bridge=c-major"}
				}
				if _, dup := sceneKeys[scene]; dup {
					return out, usage("--scene-key is given twice for scene %s", scene)
				}
				sceneKeys[scene] = spec
			}
		default:
			return out, usage("unknown flag %s", name)
		}
	}
	if len(roles) > 0 {
		out.options.Roles = roles
	}
	if len(sceneKeys) > 0 {
		out.options.SceneKeys = sceneKeys
	}
	out.options.FixPlan = out.fixPlan
	if out.listTimelines && out.codes {
		return out, usage("--timelines and --codes are two lists; ask for one")
	}
	if (out.listTimelines || out.codes) && (out.path != "" || out.otherFlags) {
		return out, usage("--timelines and --codes list a table and take no score or other flag, except --json")
	}
	if err := scoretheory.ValidateOptions(out.options); err != nil {
		return out, err
	}
	return out, nil
}

// theoryListing prints the table of named timelines or of finding codes.
func theoryListing(stdout io.Writer, args theoryArgs) int {
	if args.listTimelines {
		table := scoretheory.TimelineTable()
		if args.asJSON {
			_ = writeAgentJSON(stdout, theoryTimelinesDocument{Schema: scoretheory.TimelinesSchema, OK: true, Timelines: table})
			return 0
		}
		idWidth, rowWidth := 0, 0
		for _, t := range table {
			idWidth = max(idWidth, len(t.ID))
			rowWidth = max(rowWidth, len(t.Row))
		}
		for _, t := range table {
			euclid := fmt.Sprintf("E(%d,%d)", t.Euclid.K, t.Euclid.N)
			if t.Euclid.Is && t.Euclid.Rotation > 0 {
				euclid += fmt.Sprintf(" delayed %d", t.Euclid.Rotation)
			} else if !t.Euclid.Is {
				euclid = fmt.Sprintf("not Euclidean, %d from %s", t.Euclid.Distance, euclid)
			}
			cite := t.Source
			if t.SourceRef != "" {
				cite += ": " + t.SourceRef + ", " + t.SourceURL
			}
			fmt.Fprintf(stdout, "%-*s  %-*s  %s  [%s]  %s\n", idWidth, t.ID, rowWidth, t.Row, t.Name, cite, euclid)
		}
		return 0
	}
	table := scoretheory.Codes()
	if args.asJSON {
		_ = writeAgentJSON(stdout, theoryCodesDocument{Schema: scoretheory.CodesSchema, OK: true, Codes: table})
		return 0
	}
	width := 0
	for _, c := range table {
		width = max(width, len(c.Code))
	}
	for _, c := range table {
		fmt.Fprintf(stdout, "%-*s  loop %-4s  voices %-4s  modal %-4s  %s [%s: %s]\n", width, c.Code, c.Severity.Loop, c.Severity.Voices, c.Severity.Modal, c.Tests, c.Source, c.SourceRef)
	}
	return 0
}
