package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// legacyJavaScriptStart holds the SHA-256 prefix (first 16 hex digits) of
// every path listed in testdata/legacy-js when the ratchet landed, in one
// block per list so that retiring a line edits only that list's block. The
// set must equal exactly the digests of the union of all list lines: a digest
// no list uses fails, so a retired path cannot be re-listed without a
// reviewed edit to this set. TS-16 removes the set and the list reading once
// the lists are empty.
var legacyJavaScriptStart = map[string]bool{
	// browser-audio-loaders (browser-audio-loaders.txt)
	"455ddfa4620b70be": true,
	"5832ce445c518050": true,
	"81ad1ae23da80aff": true,
	"d0d2ebba22816f5f": true,
	"d64255f5e352bf60": true,
	// browser-demo (browser-demo.txt)
	"2778138b6df4f655": true,
	"60a226a681952529": true,
	"6c94d413bc5d0e0f": true,
	"942f89e180641ff4": true,
	"b88df2a14d74dc4e": true,
	"cd889ac2ac0c9135": true,
	"f7a73b95343e6bae": true,
	"fdc1bb417aff0264": true,
	// cmd-cicada-audio-scripts (cmd-cicada-audio-scripts.txt)
	"62f5442079955fff": true,
	"ad16a879dcc22aef": true,
	// cmd-cicada-live-scripts (cmd-cicada-live-scripts.txt)
	"6585a5eced2b2fb6": true,
	"700315b5ea3c8ce7": true,
	"cb968405854d4901": true,
	// cmd-cicada-page-tests (cmd-cicada-page-tests.txt)
	"0702a7c16608fba5": true,
	"262a0c70edd5d549": true,
	"28f7b5ceb04b9d40": true,
	"2a736e13290b4c31": true,
	"2ca2687e3ca18d86": true,
	"34b00045064f873a": true,
	"3a676313aaa7aa69": true,
	"470917b6af737baa": true,
	"574587d53290d901": true,
	"787a5db8061022b1": true,
	"7b5fa9ac10d73a9d": true,
	"7fcc866d3729a6f7": true,
	"87d2021c117524ab": true,
	"9b6b3195f5522d4d": true,
	"aeaa394fe340951c": true,
	"e0dfd60637bc7821": true,
	"e75558e3570698f3": true,
	"f43837545c69b5a5": true,
	// cmd-cicada-ui-scripts (cmd-cicada-ui-scripts.txt)
	"02c8030a273d4228": true,
	"163e1385f240d4bf": true,
	"20cb4a2754c117cf": true,
	"3f25f7365ead4a2c": true,
	"577c3b0a17be08d0": true,
	"646d110aa141e25c": true,
	"b033af3c50364c15": true,
	"b3257f577b46ca2e": true,
	"e8babd408eb37ee0": true,
	// cpu-harness-and-parity-client (cpu-harness-and-parity-client.txt)
	"597734d5318925f4": true,
	"b35e51c5c633c33a": true,
	"ef1c7667a62c4197": true,
	// desktop-scripts (desktop-scripts.txt)
	"19410735b605061c": true,
	"1ba7b1671c54d867": true,
	"1d5795140c6de467": true,
	"1dd4d431627eaced": true,
	"1f27870844f6cd79": true,
	"27d2800e879f47b5": true,
	"28c4d2ab64c94ccd": true,
	"2c8e891982263e21": true,
	"35368f95174e6b5c": true,
	"4b6bfe5919b649eb": true,
	"4fbf15a2df8dbeb3": true,
	"5052272814ad2554": true,
	"54e6895f6c197a72": true,
	"56f4e63ccf2e7016": true,
	"5b45960e038e3eea": true,
	"5f46ce0a854605ba": true,
	"6532722d52b7fb34": true,
	"6d9d3b2aa07ef222": true,
	"7868ea3653247107": true,
	"7f374f1240050db4": true,
	"802ba4c20c290dc7": true,
	"8177ac2849a963dd": true,
	"96627602a51063ae": true,
	"9e5be74cc1f77234": true,
	"a33445eac14dead2": true,
	"a4321d5a20205682": true,
	"a670e58b4ea5bb03": true,
	"a6c3ab9cfceec5f2": true,
	"a981b7dbc8fd7169": true,
	"aec872bee3319d65": true,
	"b247383f6b203dea": true,
	"b80bdeb3d0e0a4dc": true,
	"b8dc434f5365719e": true,
	"c544b6fdfaffd4cd": true,
	"cd4751036e682bc5": true,
	"d15d97bb9e15c7d5": true,
	"de74f0c6bdd6b143": true,
	"e03fbb329e5cf9cc": true,
	"e3b9f826d9604b2d": true,
	"e3fc7513614f8999": true,
	"e60fc607c165dbd7": true,
	"eb910be477279915": true,
	"f5dc03f7b8b19b27": true,
	"f5de06eabbcb17ea": true,
	"fafbf92b1a6c3a84": true,
	// host-web (host-web.txt)
	"0f73d185cc9a0fe7": true,
	"19c85b1b6186db8d": true,
	"22a70e7ee3de77dd": true,
	"3ddd93624d154e69": true,
	"4d3c861ecba84032": true,
	"557e1a58f7544cff": true,
	"6a6fd91536f1a30a": true,
	"6df4499d504c9b6d": true,
	"7ce0ec4caffcc8a5": true,
	"7f4083fadab83da8": true,
	"a6ed922596ad1594": true,
	"af075f6304115304": true,
	"b85c58d3135907c5": true,
	"c934f09c48916db0": true,
	"c9acbeea341a3ed8": true,
	"d73a1a96d2195d69": true,
	"e13f9f3f11a260be": true,
	"edf32c667da54694": true,
	"f221112b404be693": true,
	"fbcdf7e82b7f3286": true,
	"fc8ba918ae00cff1": true,
	// inline-scripts (inline-scripts.txt)
	"0d49ba0d2b46c660": true,
	"1a5daa67c4438c3b": true,
	"3be125c55d371d45": true,
	"4db82f76c5aa8ec1": true,
	"78e7d0798a07afc0": true,
	"8bc78e6c604cff09": true,
	"8dfdf32270632c64": true,
	"fe3a1e5c3286d395": true,
	"fe9d98b368550eef": true,
	// node-scripts (node-scripts.txt)
	"0f00140a58a18fbd": true,
	"183a5e6f9873fa51": true,
	"20f87c8b80fe896f": true,
	"24548e754c372a65": true,
	"2c1062af005e4e1d": true,
	"2f85f9ffc618b2ed": true,
	"5231fd2fbcfb5a9f": true,
	"7c61cf67f80b3dde": true,
	"dbb890da0b9e5231": true,
	// shipped-code (shipped-code.txt)
	"02faaf114ecf6d6a": true,
	"1778ab5974e83aaa": true,
	"2146d449954b86c5": true,
	"5fa95299d60eb681": true,
	"d56eed5fcbbf15f5": true,
	// unused-scripts (unused-scripts.txt)
	"18b62a8e8cac0ed1": true,
	"28b193d21bfd8c85": true,
	"2f17f03e757f7a51": true,
	"bc8323d0b19f2791": true,
	// workstation-browser (workstation-browser.txt)
	"040ad1830599e2db": true,
	"045d97b66484030a": true,
	"05cd774e7c0f731e": true,
	"068a9f89ce3c28df": true,
	"0915f709627cac22": true,
	"0c65f8bddba3c02c": true,
	"125ca333de58a179": true,
	"13cd1e1b2caf5291": true,
	"18c889d589aee2a2": true,
	"1b1c49559820eccb": true,
	"26939ad6c4a38507": true,
	"2b7f53693ac6f963": true,
	"31a259f4dbbf0a2b": true,
	"33bd721894b93a04": true,
	"365ac1bafc346a30": true,
	"370151176c0ea845": true,
	"3732581fcc90c9d6": true,
	"3b61004f0fb595f9": true,
	"3b641b0aa3ba2d73": true,
	"3bf50a696c6a5a8e": true,
	"3cfa58e598450259": true,
	"3ee724f059cd6448": true,
	"3ff8b7fef7413e38": true,
	"43b4e2c989d69755": true,
	"4680bfb4386b15fd": true,
	"47bc2820c2540ae2": true,
	"486c35236fb363f9": true,
	"49caeae88c039b0a": true,
	"4d10b9c8bf8c735e": true,
	"59212f5ec1b2ca72": true,
	"627b785ff0f49de1": true,
	"6886af022b0b3ca3": true,
	"6cc33b2da7bd5b37": true,
	"70376a35fccc078c": true,
	"74039e0e41474b2a": true,
	"7547f26e8cc083f6": true,
	"78f177f2f40cdaca": true,
	"7ea349746f4606a1": true,
	"801c0e69f00d11c6": true,
	"8a8d38a3f6e4d38f": true,
	"8b67054cbce077f9": true,
	"8e74257f4b2757ef": true,
	"8f0786182667808c": true,
	"9387c751fb725a4e": true,
	"96dd52c844f3abf1": true,
	"98b2e119a5d9fe2c": true,
	"995a278204ac053c": true,
	"99992d7d48fb7080": true,
	"9afa45c99f5a8817": true,
	"9b988f0c869e734d": true,
	"9c63b4084f3158f4": true,
	"a24776e7e196b7fd": true,
	"a413cc34c5e1609b": true,
	"a84aa9925c3f8017": true,
	"ac70be5fe73dbeb4": true,
	"ad26b2ac5d19ed43": true,
	"b14a423215716498": true,
	"b275cee66508e4f7": true,
	"b29ca4bd902b061f": true,
	"b552933de0b36d61": true,
	"c457f514e30c8e97": true,
	"c954e1f46e349164": true,
	"ccf48b69f7e572bc": true,
	"d188c52baa689543": true,
	"d34af3429db6b3a5": true,
	"d98e4d6920e21be6": true,
	"d9ed9d54eff36565": true,
	"db835e6b1ca2e8a4": true,
	"dbae36f608fec6c8": true,
	"dde51bcf0a7d7975": true,
	"decc5e5d0b2172ed": true,
	"def4b1fccdd48776": true,
	"e659aa1a2bca237c": true,
	"e743607c18130182": true,
	"e8732498e185373a": true,
	"f1e19759439b0fe1": true,
	"f3ee80b952a3fe58": true,
	"f903b0f1351c6866": true,
	"f90c18eeef9db29b": true,
	"f996e1312db4231a": true,
	"fad4d3a71bea8a99": true,
	"fd088417f4e5e239": true,
	// workstation-startup (workstation-startup.txt)
	"04fd88d2e2643333": true,
}

const (
	jsGeneratedBannerPrefix = "// Code generated by tools/tsbuild from "
	jsGeneratedBannerSuffix = ". DO NOT EDIT."
	jsRatchetFix            = "write a .ts, .cts or .mts source in the same folder whose first line is //tsbuild:out <name> and run make tsbuild, or write .cts or .mts for code Node runs"
)

const inlineScriptFix = "move the code to a TypeScript module loaded by src="

// htmlScriptPattern matches a script element; bar_guard_test.go uses the same pattern.
var htmlScriptPattern = regexp.MustCompile(`(?is)(<script\b[^>]*>)(.*?)(</script\s*>)`)
var scriptSrcPattern = regexp.MustCompile(`(?i)\bsrc\s*=`)
var nodeShebangPattern = regexp.MustCompile(`^#!.*\bnode\b`)

func legacyJSDigest(p string) string {
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:])[:16]
}

// parseGeneratedBanner reports whether line is a tsbuild banner and, if so,
// the source path it names.
func parseGeneratedBanner(line string) (string, bool) {
	if !strings.HasPrefix(line, jsGeneratedBannerPrefix) || !strings.HasSuffix(line, jsGeneratedBannerSuffix) {
		return "", false
	}
	src := strings.TrimSuffix(strings.TrimPrefix(line, jsGeneratedBannerPrefix), jsGeneratedBannerSuffix)
	return src, true
}

func generatedSourceValid(jsPath, src string, existing map[string]bool, firstLines map[string]string) (bool, string) {
	if src == "" || strings.Contains(src, "/") || path.Base(src) != src {
		return false, fmt.Sprintf("banner names %q, which is not a source file in the same folder", src)
	}
	if strings.HasSuffix(src, ".d.ts") || strings.HasSuffix(src, ".d.cts") || strings.HasSuffix(src, ".d.mts") {
		return false, fmt.Sprintf("banner names %q, which is a declaration file (.d.ts, .d.cts or .d.mts) and cannot produce JavaScript", src)
	}
	if !strings.HasSuffix(src, ".ts") && !strings.HasSuffix(src, ".cts") && !strings.HasSuffix(src, ".mts") {
		return false, fmt.Sprintf("banner names %q, which is not a .ts, .cts or .mts source", src)
	}
	srcPath := src
	if dir := path.Dir(jsPath); dir != "." {
		srcPath = dir + "/" + src
	}
	if !existing[srcPath] {
		return false, fmt.Sprintf("declaring source %s does not exist", srcPath)
	}
	want := "//tsbuild:out " + path.Base(jsPath)
	if firstLines[srcPath] != want {
		return false, fmt.Sprintf("declaring source %s first line is %q, want %q", srcPath, firstLines[srcPath], want)
	}
	return true, ""
}

type legacyJSInput struct {
	jsFiles      []string
	inlineFiles  []string
	esFiles      []string
	shebangFiles []string
	existing     map[string]bool
	firstLines   map[string]string
	lists        map[string][]string
	frozen       map[string]bool
}

// legacyJSViolations applies every ratchet rule to a constructed file list.
func legacyJSViolations(in legacyJSInput) []string {
	var violations []string
	listNames := make([]string, 0, len(in.lists))
	for name := range in.lists {
		listNames = append(listNames, name)
	}
	sort.Strings(listNames)
	listedIn := map[string][]string{}
	inlineListed := map[string]bool{}
	usedDigests := map[string]bool{}
	for _, name := range listNames {
		lines := in.lists[name]
		listPath := "cmd/cicada/testdata/legacy-js/" + name + ".txt"
		if len(lines) == 0 {
			violations = append(violations, fmt.Sprintf("%s: empty legacy JavaScript list; delete the file", listPath))
			continue
		}
		for i, line := range lines {
			if line == "" {
				violations = append(violations, fmt.Sprintf("%s: blank line %d; lists hold one path per line with no blank lines", listPath, i+1))
				continue
			}
			if i > 0 && lines[i-1] != "" && lines[i-1] >= line {
				violations = append(violations, fmt.Sprintf("%s: lines must be sorted and unique (line %d: %s)", listPath, i+1, line))
			}
			usedDigests[legacyJSDigest(line)] = true
			if name == "inline-scripts" {
				inlineListed[line] = true
			} else {
				listedIn[line] = append(listedIn[line], name)
			}
			if !in.existing[line] {
				violations = append(violations, fmt.Sprintf("%s: listed in %s but does not exist; remove its line from that list", line, listPath))
			}
			if !in.frozen[legacyJSDigest(line)] {
				violations = append(violations, fmt.Sprintf("%s: listed in %s but is not in the frozen set (legacyJavaScriptStart); a new JavaScript path cannot be added to a list without editing that set in review", line, listPath))
			}
			if name != "inline-scripts" {
				if _, banner := parseGeneratedBanner(in.firstLines[line]); banner {
					violations = append(violations, fmt.Sprintf("%s: listed in %s but carries the generated banner; remove its line from that list", line, listPath))
				}
			}
		}
	}
	var unused []string
	for digest := range in.frozen {
		if !usedDigests[digest] {
			unused = append(unused, digest)
		}
	}
	sort.Strings(unused)
	for _, digest := range unused {
		violations = append(violations, fmt.Sprintf("legacyJavaScriptStart: digest %s is not used by any legacy list; remove digest %s from legacyJavaScriptStart", digest, digest))
	}
	inlineSet := map[string]bool{}
	for _, f := range in.inlineFiles {
		inlineSet[f] = true
	}
	if lines, ok := in.lists["inline-scripts"]; ok {
		for _, line := range lines {
			if line != "" && !inlineSet[line] {
				violations = append(violations, fmt.Sprintf("%s: listed in cmd/cicada/testdata/legacy-js/inline-scripts.txt but has no inline <script> body; remove its line from that list", line))
			}
		}
	}
	sortedJS := append([]string(nil), in.jsFiles...)
	sort.Strings(sortedJS)
	for _, file := range sortedJS {
		names := listedIn[file]
		if len(names) > 1 {
			violations = append(violations, fmt.Sprintf("%s: appears in more than one legacy list (%s); keep it in exactly one", file, strings.Join(names, ", ")))
		}
		if src, banner := parseGeneratedBanner(in.firstLines[file]); banner {
			if ok, reason := generatedSourceValid(file, src, in.existing, in.firstLines); !ok {
				violations = append(violations, fmt.Sprintf("%s: generated banner but %s; %s", file, reason, jsRatchetFix))
			}
			continue
		}
		if len(names) == 0 {
			violations = append(violations, fmt.Sprintf("%s: hand-written JavaScript not in any legacy list and not generated; %s", file, jsRatchetFix))
		}
	}
	sortedES := append([]string(nil), in.esFiles...)
	sort.Strings(sortedES)
	for _, file := range sortedES {
		violations = append(violations, fmt.Sprintf("%s: hand-written JavaScript with a %s extension is not allowed; %s", file, strings.ToLower(path.Ext(file)), jsRatchetFix))
	}
	sortedShebang := append([]string(nil), in.shebangFiles...)
	sort.Strings(sortedShebang)
	for _, file := range sortedShebang {
		violations = append(violations, fmt.Sprintf("%s: extensionless file with a node shebang is hand-written JavaScript; %s", file, jsRatchetFix))
	}
	sortedInline := append([]string(nil), in.inlineFiles...)
	sort.Strings(sortedInline)
	for _, file := range sortedInline {
		if !inlineListed[file] {
			violations = append(violations, fmt.Sprintf("%s: inline <script> body in a .html, .gsx or .go file; %s", file, inlineScriptFix))
		}
	}
	return violations
}

func firstLineOfFile(fullPath string) string {
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.Split(string(data), "\n")[0], "\r")
}

type javaScriptRatchetScan struct {
	existing     map[string]bool
	jsFiles      []string
	inlineFiles  []string
	esFiles      []string
	shebangFiles []string
	firstLines   map[string]string
}

func hasInlineScriptBody(data []byte) bool {
	for _, m := range htmlScriptPattern.FindAllSubmatch(data, -1) {
		if scriptSrcPattern.Match(m[1]) {
			continue
		}
		if len(bytes.TrimSpace(m[2])) > 0 {
			return true
		}
	}
	return false
}

// scanJavaScriptRatchet collects tracked and untracked files. Tracked files
// are never skipped for a node_modules segment; untracked installs under
// node_modules are skipped. .es/.es6 and node-shebang files count only when tracked.
func scanJavaScriptRatchet(root string) (javaScriptRatchetScan, error) {
	scan := javaScriptRatchetScan{existing: map[string]bool{}, firstLines: map[string]string{}}
	listFiles := func(args ...string) ([]string, error) {
		full := append([]string{"ls-files", "-z"}, args...)
		command := exec.Command("git", full...)
		command.Dir = root
		out, err := command.Output()
		if err != nil {
			return nil, fmt.Errorf("git %s: %w", strings.Join(full, " "), err)
		}
		var files []string
		for _, p := range strings.Split(string(out), "\x00") {
			if p != "" {
				files = append(files, p)
			}
		}
		return files, nil
	}
	cached, err := listFiles("--cached")
	if err != nil {
		return scan, err
	}
	others, err := listFiles("--others", "--exclude-standard")
	if err != nil {
		return scan, err
	}
	add := func(p string, tracked bool) error {
		fullPath := filepath.Join(root, filepath.FromSlash(p))
		info, err := os.Stat(fullPath)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		scan.existing[p] = true
		ext := strings.ToLower(path.Ext(p))
		switch ext {
		case ".js", ".cjs", ".mjs", ".jsx":
			scan.jsFiles = append(scan.jsFiles, p)
		case ".es", ".es6":
			if tracked {
				scan.esFiles = append(scan.esFiles, p)
			}
		}
		if tracked && path.Ext(path.Base(p)) == "" {
			line := firstLineOfFile(fullPath)
			scan.firstLines[p] = line
			if nodeShebangPattern.MatchString(line) {
				scan.shebangFiles = append(scan.shebangFiles, p)
			}
		}
		if ext == ".html" || ext == ".gsx" || ext == ".go" {
			data, err := os.ReadFile(fullPath)
			if err != nil {
				return err
			}
			if hasInlineScriptBody(data) {
				scan.inlineFiles = append(scan.inlineFiles, p)
			}
		}
		return nil
	}
	for _, p := range cached {
		if err := add(p, true); err != nil {
			return scan, err
		}
	}
	for _, p := range others {
		skip := false
		for _, segment := range strings.Split(p, "/") {
			if segment == "node_modules" {
				skip = true
			}
		}
		if !skip {
			if err := add(p, false); err != nil {
				return scan, err
			}
		}
	}
	for _, file := range scan.jsFiles {
		if _, ok := scan.firstLines[file]; !ok {
			scan.firstLines[file] = firstLineOfFile(filepath.Join(root, filepath.FromSlash(file)))
		}
		if src, banner := parseGeneratedBanner(scan.firstLines[file]); banner && !strings.Contains(src, "/") {
			srcPath := src
			if dir := path.Dir(file); dir != "." {
				srcPath = dir + "/" + src
			}
			if _, ok := scan.firstLines[srcPath]; !ok {
				scan.firstLines[srcPath] = firstLineOfFile(filepath.Join(root, filepath.FromSlash(srcPath)))
			}
		}
	}
	return scan, nil
}

func checkNoHandWrittenJavaScript(t *testing.T, root string) {
	t.Helper()
	scan, err := scanJavaScriptRatchet(root)
	if err != nil {
		t.Fatal(err)
	}
	lists := map[string][]string{}
	listDir := filepath.Join(root, "cmd", "cicada", "testdata", "legacy-js")
	entries, err := os.ReadDir(listDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(listDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(entry.Name(), ".txt")
		if len(data) == 0 {
			lists[name] = []string{}
			continue
		}
		lists[name] = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
	input := legacyJSInput{jsFiles: scan.jsFiles, inlineFiles: scan.inlineFiles, esFiles: scan.esFiles, shebangFiles: scan.shebangFiles, existing: scan.existing, firstLines: scan.firstLines, lists: lists, frozen: legacyJavaScriptStart}
	for _, violation := range legacyJSViolations(input) {
		t.Errorf("%s", violation)
	}
}

func TestJavaScriptRatchetRules(t *testing.T) {
	legacy := "web/old.js"
	generated := "web/new.js"
	generatedSrc := "web/new.ts"
	banner := "// Code generated by tools/tsbuild from new.ts. DO NOT EDIT."
	cases := []struct {
		name         string
		jsFiles      []string
		inlineFiles  []string
		esFiles      []string
		shebangFiles []string
		existing     map[string]bool
		firstLines   map[string]string
		lists        map[string][]string
		frozenExtra  []string
		noFreeze     bool
		wantSub      string
		wantSubs     []string
	}{
		{
			name:       "listed legacy file passes",
			jsFiles:    []string{legacy},
			existing:   map[string]bool{legacy: true},
			firstLines: map[string]string{legacy: "console.log(1)"},
			lists:      map[string][]string{"host-web": {legacy}},
		},
		{
			name:       "unlisted hand-written file fails and names the fix",
			jsFiles:    []string{"web/zz_probe.js"},
			existing:   map[string]bool{"web/zz_probe.js": true},
			firstLines: map[string]string{"web/zz_probe.js": "console.log(1)"},
			lists:      map[string][]string{},
			wantSubs:   []string{"web/zz_probe.js: hand-written JavaScript not in any legacy list and not generated; " + jsRatchetFix, ".ts, .cts or .mts source"},
		},
		{
			name:     "listed file deleted without removing its line fails",
			existing: map[string]bool{},
			lists:    map[string][]string{"host-web": {legacy}},
			noFreeze: true,
			wantSub:  "does not exist",
		},
		{
			name:       "path in two lists fails",
			jsFiles:    []string{legacy},
			existing:   map[string]bool{legacy: true},
			firstLines: map[string]string{legacy: "x"},
			lists:      map[string][]string{"a-list": {legacy}, "b-list": {legacy}},
			wantSub:    "more than one",
		},
		{
			name:       "unsorted list fails",
			jsFiles:    []string{"web/a.js", "web/b.js"},
			existing:   map[string]bool{"web/a.js": true, "web/b.js": true},
			firstLines: map[string]string{"web/a.js": "x", "web/b.js": "x"},
			lists:      map[string][]string{"host-web": {"web/b.js", "web/a.js"}},
			wantSub:    "sorted",
		},
		{
			name:       "duplicate line fails",
			jsFiles:    []string{legacy},
			existing:   map[string]bool{legacy: true},
			firstLines: map[string]string{legacy: "x"},
			lists:      map[string][]string{"host-web": {legacy, legacy}},
			wantSub:    "sorted",
		},
		{
			name:       "blank line fails",
			jsFiles:    []string{legacy},
			existing:   map[string]bool{legacy: true},
			firstLines: map[string]string{legacy: "x"},
			lists:      map[string][]string{"host-web": {"", legacy}},
			wantSub:    "blank",
		},
		{
			name:    "empty list fails",
			lists:   map[string][]string{"host-web": {}},
			wantSub: "empty",
		},
		{
			name:       "new path not in frozen set fails",
			jsFiles:    []string{"web/new-legacy.js"},
			existing:   map[string]bool{"web/new-legacy.js": true},
			firstLines: map[string]string{"web/new-legacy.js": "x"},
			lists:      map[string][]string{"host-web": {"web/new-legacy.js"}},
			noFreeze:   true,
			wantSub:    "frozen",
		},
		{
			name:       "listed file carrying generated banner fails",
			jsFiles:    []string{generated},
			existing:   map[string]bool{generated: true, generatedSrc: true},
			firstLines: map[string]string{generated: banner, generatedSrc: "//tsbuild:out new.js"},
			lists:      map[string][]string{"host-web": {generated}},
			wantSub:    "generated banner",
		},
		{
			name:       "banner with no declaring source fails",
			jsFiles:    []string{generated},
			existing:   map[string]bool{generated: true},
			firstLines: map[string]string{generated: banner},
			lists:      map[string][]string{},
			wantSub:    "generated",
		},
		{
			name:       "valid generated file passes",
			jsFiles:    []string{generated},
			existing:   map[string]bool{generated: true, generatedSrc: true},
			firstLines: map[string]string{generated: banner, generatedSrc: "//tsbuild:out new.js"},
			lists:      map[string][]string{},
		},
		{
			name:       "valid generated file from a .cts source passes",
			jsFiles:    []string{"web/new.cjs"},
			existing:   map[string]bool{"web/new.cjs": true, "web/new.cts": true},
			firstLines: map[string]string{"web/new.cjs": "// Code generated by tools/tsbuild from new.cts. DO NOT EDIT.", "web/new.cts": "//tsbuild:out new.cjs"},
			lists:      map[string][]string{},
		},
		{
			name:       "valid generated file from a .mts source passes",
			jsFiles:    []string{"web/new.mjs"},
			existing:   map[string]bool{"web/new.mjs": true, "web/new.mts": true},
			firstLines: map[string]string{"web/new.mjs": "// Code generated by tools/tsbuild from new.mts. DO NOT EDIT.", "web/new.mts": "//tsbuild:out new.mjs"},
			lists:      map[string][]string{},
		},
		{
			name:        "unused frozen digest fails",
			existing:    map[string]bool{},
			lists:       map[string][]string{},
			frozenExtra: []string{legacyJSDigest("web/retired.js")},
			wantSubs:    []string{"remove digest " + legacyJSDigest("web/retired.js") + " from legacyJavaScriptStart"},
		},
		{
			name:       "banner naming a declaration source fails",
			jsFiles:    []string{generated},
			existing:   map[string]bool{generated: true, "web/new.d.ts": true},
			firstLines: map[string]string{generated: "// Code generated by tools/tsbuild from new.d.ts. DO NOT EDIT.", "web/new.d.ts": "//tsbuild:out new.js"},
			lists:      map[string][]string{},
			wantSubs:   []string{"new.d.ts", "declaration"},
		},
		{
			name:     ".es6 and .es files fail",
			esFiles:  []string{"web/a.es6", "web/b.es"},
			existing: map[string]bool{"web/a.es6": true, "web/b.es": true},
			lists:    map[string][]string{},
			wantSubs: []string{"web/a.es6", "web/b.es", jsRatchetFix},
		},
		{
			name:         "node shebang extensionless file fails",
			shebangFiles: []string{"tools/run"},
			existing:     map[string]bool{"tools/run": true},
			lists:        map[string][]string{},
			wantSubs:     []string{"tools/run", "node shebang", jsRatchetFix},
		},
		{
			name:        "unlisted inline script fails and names the fix",
			inlineFiles: []string{"web/page.html"},
			existing:    map[string]bool{"web/page.html": true},
			lists:       map[string][]string{},
			wantSubs:    []string{"web/page.html", "move the code to a TypeScript module loaded by src="},
		},
		{
			name:        "listed inline script passes",
			inlineFiles: []string{"web/page.html"},
			existing:    map[string]bool{"web/page.html": true},
			lists:       map[string][]string{"inline-scripts": {"web/page.html"}},
		},
		{
			name:     "listed inline script that is gone fails",
			existing: map[string]bool{"web/page.html": true},
			lists:    map[string][]string{"inline-scripts": {"web/page.html"}},
			wantSubs: []string{"web/page.html", "remove its line"},
		},
		{
			name:       "banner whose source does not declare the output fails",
			jsFiles:    []string{generated},
			existing:   map[string]bool{generated: true, generatedSrc: true},
			firstLines: map[string]string{generated: banner, generatedSrc: "// something else"},
			lists:      map[string][]string{},
			wantSub:    "generated",
		},
		{
			name:       "banner naming a source in another folder fails",
			jsFiles:    []string{generated},
			existing:   map[string]bool{generated: true, "web/sub/new.ts": true},
			firstLines: map[string]string{generated: "// Code generated by tools/tsbuild from sub/new.ts. DO NOT EDIT.", "web/sub/new.ts": "//tsbuild:out new.js"},
			lists:      map[string][]string{},
			wantSubs:   []string{"web/new.js: generated banner but banner names \"sub/new.ts\", which is not a source file in the same folder; " + jsRatchetFix},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frozen := map[string]bool{}
			if !tc.noFreeze {
				for _, lines := range tc.lists {
					for _, p := range lines {
						if p != "" {
							frozen[legacyJSDigest(p)] = true
						}
					}
				}
			}
			for _, d := range tc.frozenExtra {
				frozen[d] = true
			}
			if tc.existing == nil {
				tc.existing = map[string]bool{}
			}
			if tc.firstLines == nil {
				tc.firstLines = map[string]string{}
			}
			got := legacyJSViolations(legacyJSInput{jsFiles: tc.jsFiles, inlineFiles: tc.inlineFiles, esFiles: tc.esFiles, shebangFiles: tc.shebangFiles, existing: tc.existing, firstLines: tc.firstLines, lists: tc.lists, frozen: frozen})
			if tc.wantSub == "" && len(tc.wantSubs) == 0 {
				if len(got) != 0 {
					t.Errorf("violations = %v, want none", got)
				}
				return
			}
			joined := strings.Join(got, "\n")
			if tc.wantSub != "" && !strings.Contains(joined, tc.wantSub) {
				t.Errorf("violations = %q, want one containing %q", joined, tc.wantSub)
			}
			for _, want := range tc.wantSubs {
				if !strings.Contains(joined, want) {
					t.Errorf("violations = %q, want one containing %q", joined, want)
				}
			}
		})
	}
	if legacyJSDigest("a/b.js") == legacyJSDigest("a/c.js") {
		t.Error("digests collide for distinct paths")
	}
	if len(legacyJSDigest("a/b.js")) != 16 {
		t.Errorf("digest length = %d, want 16", len(legacyJSDigest("a/b.js")))
	}
}

func TestJavaScriptRatchetCollector(t *testing.T) {
	root := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		command := exec.Command("git", args...)
		command.Dir = root
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(p, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit("init")
	runGit("config", "user.email", "ratchet@example.invalid")
	runGit("config", "user.name", "ratchet")
	write("web/A.JS", "console.log(1)\n")
	write("web/u.js", "console.log(2)\n")
	write("node_modules/helper/index.js", "console.log(3)\n")
	write("node_modules/ignored/x.js", "console.log(4)\n")
	write("web/a.es6", "console.log(5)\n")
	write("tools/run", "#!/usr/bin/env node\nconsole.log(6)\n")
	write("web/page.html", "<script>console.log(7)</script>\n")
	write("web/plain.html", "<script src=\"app.mts\"></script>\n")
	runGit("add", "web/A.JS", "node_modules/helper/index.js", "web/a.es6", "tools/run", "web/page.html", "web/plain.html")
	scan, err := scanJavaScriptRatchet(root)
	if err != nil {
		t.Fatal(err)
	}
	contains := func(files []string, want string) bool {
		for _, f := range files {
			if f == want {
				return true
			}
		}
		return false
	}
	cases := []struct {
		name  string
		files []string
		want  string
	}{
		{"uppercase extension", scan.jsFiles, "web/A.JS"},
		{"untracked file", scan.jsFiles, "web/u.js"},
		{"tracked node_modules file", scan.jsFiles, "node_modules/helper/index.js"},
		{".es6 file", scan.esFiles, "web/a.es6"},
		{"shebang file", scan.shebangFiles, "tools/run"},
		{"inline script", scan.inlineFiles, "web/page.html"},
	}
	for _, tc := range cases {
		if !contains(tc.files, tc.want) {
			t.Errorf("%s: %q not in %v", tc.name, tc.want, tc.files)
		}
	}
	if contains(scan.jsFiles, "node_modules/ignored/x.js") {
		t.Errorf("untracked node_modules file must be skipped, jsFiles = %v", scan.jsFiles)
	}
	if contains(scan.inlineFiles, "web/plain.html") {
		t.Errorf("script with src= and empty body must not count, inlineFiles = %v", scan.inlineFiles)
	}
	if !scan.existing["node_modules/helper/index.js"] {
		t.Error("tracked node_modules file must be in existing")
	}
}
