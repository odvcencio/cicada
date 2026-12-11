package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// This file decides what of a command line the run log keeps. The log promises
// to hold no names, prompts or text of the user's (docs/manual/telemetry.md),
// so the arguments are cleaned before the run begins.

// maxRunArgBytes is the longest argument the run log keeps as it was written.
const maxRunArgBytes = 128

// freeTextFlags are, for each command, the flags whose value is text that the
// user wrote: a prompt, a metadata value, a person's name or the name of
// something new. The run line keeps the flag and replaces its value with
// <text>. Names of things that already exist in the score (--tracks, --state,
// --macro, --lane) and numbers are kept: they hold no free text, and the
// general rule below still replaces any value with white space or JSON.
var freeTextFlags = map[string]map[string]bool{
	"styles":      {"recall": true},
	"render":      {"meta": true},
	"stems":       {"meta": true},
	"apply":       {"author": true, "session": true},
	"asset":       {"name": true},
	"fit-model":   {"name": true},
	"record-kit":  {"name": true},
	"record-pack": {"name": true},
}

// subCommands are the words that follow a command that has actions. Any other
// word there may be a typing mistake or a name, so the whole command is
// recorded as unknown.
var subCommands = map[string]map[string]bool{
	"asset":  {"add": true},
	"clip":   {"normalize": true},
	"gen":    {"rhythm": true},
	"lib":    {"list": true, "show": true, "new": true, "update": true, "vendor": true},
	"plugin": {"list": true, "inspect": true, "freeze": true, "unfreeze": true},
}

// runInfoFlags are the flags that may stand where a command is expected.
var runInfoFlags = map[string]bool{"--help": true, "-h": true, "--version": true, "-version": true, "-v": true}

// knownCommand reports whether name is a command of cicada.
func knownCommand(name string) bool {
	if name == "help" {
		return true
	}
	for _, entries := range [][]commandHelpEntry{commandHelpEntries, extraCommandHelpEntries} {
		for _, entry := range entries {
			if entry.name == name {
				return true
			}
		}
	}
	return false
}

// cleanRunArgs is os.Args as the run log may keep it: the command only when it
// is a known one (any other first word is recorded as "unknown", with no
// arguments), an action word only from the command's own list (any other makes
// the whole command unknown), paths under
// the home folder written as ~/..., the value of a free-text flag replaced with
// <text>, and any other argument that holds white space, ://, or @, starts with { or [, or
// is longer than 128 bytes replaced with <text N bytes>.
func cleanRunArgs(args []string, home string) []string {
	if len(args) < 2 {
		return args
	}
	unknown := []string{args[0], "unknown"}
	first := args[1]
	out := []string{args[0], first}
	rest := args[2:]
	command := ""
	switch {
	case strings.HasPrefix(first, "-"):
		if !runInfoFlags[first] {
			return unknown
		}
	case knownCommand(first):
		command = first
	default:
		return unknown
	}
	if command == "help" && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		topic := "unknown"
		if knownCommand(rest[0]) {
			topic = rest[0]
		}
		out = append(out, topic)
		rest = rest[1:]
	}
	if actions := subCommands[command]; actions != nil && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		if !actions[rest[0]] {
			return unknown
		}
		out = append(out, rest[0])
		rest = rest[1:]
	}
	textFlags := freeTextFlags[command]
	valueIsText := false
	for _, arg := range rest {
		switch {
		case valueIsText:
			valueIsText = false
			out = append(out, "<text>")
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			name, value, hasValue := strings.Cut(arg, "=")
			bare := strings.TrimLeft(name, "-")
			switch {
			case textFlags[bare] && hasValue:
				out = append(out, name+"=<text>")
			case textFlags[bare]:
				out = append(out, name)
				valueIsText = true
			case hasValue:
				out = append(out, name+"="+cleanRunArg(value, home))
			default:
				out = append(out, cleanRunArg(name, home))
			}
		default:
			out = append(out, cleanRunArg(arg, home))
		}
	}
	return out
}

// cleanRunArg applies the general rules to one argument or flag value.
func cleanRunArg(arg, home string) string {
	if len(arg) > maxRunArgBytes || strings.Contains(arg, "://") || strings.Contains(arg, "@") || strings.HasPrefix(arg, "{") || strings.HasPrefix(arg, "[") || strings.IndexFunc(arg, unicode.IsSpace) >= 0 {
		return fmt.Sprintf("<text %d bytes>", len(arg))
	}
	return hideHome(arg, home)
}

// hideHome writes each path under the home folder in text as ~/..., so the
// user's account name is not kept. It matches the folder only where a path
// segment ends, so /home/ann is not found in /home/annette.
func hideHome(text, home string) string {
	if home == "" || home == "/" || home == string(filepath.Separator) {
		return text
	}
	for _, folder := range homeSpellings(home) {
		var out strings.Builder
		for {
			at := strings.Index(text, folder)
			if at < 0 {
				break
			}
			end := at + len(folder)
			if end < len(text) && text[end] != '/' && text[end] != '\\' {
				out.WriteString(text[:end])
				text = text[end:]
				continue
			}
			out.WriteString(text[:at])
			out.WriteString("~")
			text = text[end:]
		}
		out.WriteString(text)
		text = out.String()
	}
	return text
}

// homeSpellings are the ways the home folder is written in a path: as the
// system gives it, and with forward slashes.
func homeSpellings(home string) []string {
	spellings := []string{home}
	if slashed := filepath.ToSlash(home); slashed != home {
		spellings = append(spellings, slashed)
	}
	return spellings
}

// userHome is the user's home folder, or "" when it is unknown.
func userHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}
