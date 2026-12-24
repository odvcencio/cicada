package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func referenceRegionDigest(body string) string {
	sum := sha256.New()
	rest := body
	for {
		start := strings.Index(rest, "<input")
		if start < 0 {
			break
		}
		end := strings.IndexByte(rest[start:], '>')
		if end < 0 {
			break
		}
		end += start + 1
		_, _ = sum.Write([]byte(rest[:start]))
		_, _ = sum.Write([]byte(referenceBlankRevisionInput(rest[start:end])))
		rest = rest[end:]
	}
	_, _ = sum.Write([]byte(rest))
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

func referenceBlankRevisionInput(tag string) string {
	if len(tag) > 6 && tag[6] != ' ' && tag[6] != '\t' && tag[6] != '\n' && tag[6] != '/' && tag[6] != '>' {
		return tag
	}
	attrs := htmlAttrs(tag)
	if !strings.EqualFold(attrs["type"], "hidden") || !regionBlankedFields[attrs["name"]] {
		return tag
	}
	at := strings.Index(tag, ` value="`)
	if at < 0 {
		return tag
	}
	close := strings.IndexByte(tag[at+8:], '"')
	if close < 0 {
		return tag
	}
	return tag[:at+8] + tag[at+8+close:]
}

func TestRegionDigestMatchesFragmentReference(t *testing.T) {
	fragments := []string{
		`<input type="hidden" name="csrf_token" value="masked&amp;one">`,
		`<input name="revision" type="HIDDEN" value="r1"/>`,
		`<input type="text" name="revision" value="visible">`,
		`<input type="hidden" name="unrelated" value="x">`,
		`<inputmode type="hidden" name="revision" value="x">`,
		`<input type="hidden" name="fileRevision" value="first" name="revision" value="second">`,
		`<input type="hidden" name="source_revision" value="unterminated`,
		`<input type="hidden" name="diskRevision" value="d1"/>tail`,
	}
	for _, body := range []string{"", "text without controls", strings.Join(fragments, "\n"), strings.Repeat(strings.Join(fragments[:6], ""), 128)} {
		if got, want := regionDigest(body), referenceRegionDigest(body); got != want {
			t.Errorf("regionDigest differs for %d-byte body: got %s, want %s", len(body), got, want)
		}
	}
}

func BenchmarkRegionDigestLargePianoRoll(b *testing.B) {
	var body strings.Builder
	body.Grow(256 * 1024)
	body.WriteString(`<form>`)
	for i := 0; i < 1024; i++ {
		body.WriteString(`<input type="hidden" name="revision" value="r123456789">`)
		body.WriteString(`<input type="checkbox" name="note" value="C#4" checked>`)
		body.WriteString(`<label class="step" data-step="123" aria-label="note"><span>♪</span></label>`)
	}
	body.WriteString(`</form>`)
	input := body.String()
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = regionDigest(input)
	}
}

func TestRegionDigestBlanksOnlyRevisionFields(t *testing.T) {
	body := func(values map[string]string) string {
		field := func(name string) string { return values[name] }
		return regionBody(`<form method="post" action="/__actions/pattern">` +
			`<input type="hidden" name="csrf_token" value="` + field("csrf_token") + `" />` +
			`<input type="hidden" name="revision" value="` + field("revision") + `" />` +
			`<input name="source_revision" type="hidden" value="` + field("source_revision") + `">` +
			`<input type="hidden" value="` + field("fileRevision") + `" name="fileRevision">` +
			`<input type="hidden" name="diskRevision" value="` + field("diskRevision") + `"/>` +
			`<input type="hidden" name="generation" value="` + field("generation") + `"/>` +
			`<input type="text" name="generation" value="` + field("visibleGeneration") + `"/>` +
			`<input type="hidden" name="__gosx_return_to" value="` + field("__gosx_return_to") + `" />` +
			`<input type="hidden" name="file" value="` + field("file") + `" />` +
			`<input type="text" name="revision" value="` + field("visible") + `" />` +
			`<input type="hidden" name="revisions" value="` + field("revisions") + `" />` +
			`<button type="submit" data-value="` + field("button") + `" value="4">` + field("text") + `</button></form>`)
	}
	base := map[string]string{"csrf_token": "masked:one", "revision": "r1", "source_revision": "s1", "fileRevision": "f1", "diskRevision": "d1", "generation": "1", "visibleGeneration": "typed",
		"__gosx_return_to": "/studio?step=1", "file": "main.cicada", "visible": "typed", "revisions": "x", "button": "a", "text": "●"}
	digest := regionDigest(body(base))
	if len(digest) != 16 {
		t.Fatalf("digest %q is not a 16-digit prefix", digest)
	}
	with := func(name, value string) string {
		changed := map[string]string{}
		for key, v := range base {
			changed[key] = v
		}
		changed[name] = value
		return regionDigest(body(changed))
	}
	// The CSRF token is masked again for each response, and the revision fields
	// advance under rule R1, so neither may make a region look changed.
	for _, name := range []string{"csrf_token", "revision", "source_revision", "fileRevision", "diskRevision", "generation"} {
		if got := with(name, "changed-value"); got != digest {
			t.Errorf("changing hidden %s changed the digest", name)
		}
	}
	// Any other change is content the page must receive.
	for _, name := range []string{"__gosx_return_to", "file", "visible", "visibleGeneration", "revisions", "button", "text"} {
		if got := with(name, "changed-value"); got == digest {
			t.Errorf("changing %s left the digest unchanged", name)
		}
	}
	if regionDigest(body(base)+" ") == digest || regionDigest(strings.Replace(body(base), `action="/__actions/pattern"`, `action="/__actions/arrange"`, 1)) == digest {
		t.Error("a markup change outside the inputs left the digest unchanged")
	}
	// A tag that only starts like <input is not an input.
	inputmode := regionBody(`<inputmode type="hidden" name="revision" value="a">`)
	if regionDigest(inputmode) == regionDigest(strings.Replace(inputmode, `value="a"`, `value="b"`, 1)) {
		t.Error("an element named like input was treated as an input")
	}
}

// regionElements finds the update-region wrappers of a rendered page.
func regionElements(t *testing.T, page string) []*html.Node {
	t.Helper()
	document, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	var found []*html.Node
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			for _, attr := range node.Attr {
				if attr.Key == "data-update-region" {
					found = append(found, node)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(document)
	return found
}

func attr(node *html.Node, name string) string {
	for _, a := range node.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func TestShellUpdateRegionsAreUniqueWrappersWithOneElementChild(t *testing.T) {
	address, client, _ := testApp(t)
	for _, query := range []string{"", "?tab=session&dock=device", "?tab=mixer&dock=automation&region=code", "?pattern=p&step=3"} {
		page := getPage(t, client, address+"/studio"+query)
		regions := regionElements(t, page)
		seen := map[string]bool{}
		for _, region := range regions {
			id := attr(region, "data-update-region")
			if seen[id] {
				t.Errorf("%q: region %s appears twice", query, id)
			}
			seen[id] = true
			if attr(region, "id") != "update-"+id || attr(region, "data-region-revision") != "current" || len(attr(region, "data-region-digest")) != 16 {
				t.Errorf("%q: region %s wrapper: id=%q revision=%q digest=%q", query, id, attr(region, "id"), attr(region, "data-region-revision"), attr(region, "data-region-digest"))
			}
			// GoSX's patch receiver patches the first element child of the
			// element it finds by id, so the wrapper has exactly one.
			var children []*html.Node
			for child := region.FirstChild; child != nil; child = child.NextSibling {
				if child.Type == html.ElementNode {
					children = append(children, child)
				} else if child.Type == html.TextNode && strings.TrimSpace(child.Data) != "" {
					t.Errorf("%q: region %s has text outside its body", query, id)
				}
			}
			if len(children) != 1 || attr(children[0], "class") != "update-region__body" {
				t.Errorf("%q: region %s has %d element children", query, id, len(children))
			}
			for parent := region.Parent; parent != nil; parent = parent.Parent {
				if parent.Type == html.ElementNode && attr(parent, "data-update-region") != "" {
					t.Errorf("%q: region %s is nested in %s", query, id, attr(parent, "data-update-region"))
				}
			}
		}
		for _, id := range shellRegionIDs {
			if !seen[id] {
				t.Errorf("%q: region %s is missing", query, id)
			}
		}
		if len(seen) != len(shellRegionIDs) {
			t.Errorf("%q: %d regions on the page, %d declared", query, len(seen), len(shellRegionIDs))
		}
	}
}

func TestShellRegionDigestsIgnoreTheRemaskedToken(t *testing.T) {
	address, client, _ := testApp(t)
	digests := func() (map[string]string, string) {
		page := getPage(t, client, address+"/studio?tab=session")
		out := map[string]string{}
		for _, region := range regionElements(t, page) {
			out[attr(region, "data-update-region")] = attr(region, "data-region-digest")
		}
		return out, tokenFromPage(t, page)
	}
	first, firstToken := digests()
	second, secondToken := digests()
	if firstToken == secondToken {
		t.Skip("the session did not mask the token again; nothing to compare")
	}
	for id, digest := range first {
		if second[id] != digest {
			t.Errorf("region %s changed digest between two renders of the same state", id)
		}
	}
}

func TestShellBarAndStepReadoutStaysOutsideEveryRegion(t *testing.T) {
	// The readout is a GoSX live binding. A server snapshot inside a region
	// would move it backwards during playback.
	address, client, _ := testApp(t)
	page := getPage(t, client, address+"/studio")
	if !strings.Contains(page, `data-gosx-live-src="/api/transport"`) {
		t.Fatal("the shell lost its live position readout")
	}
	for _, region := range regionElements(t, page) {
		var walk func(*html.Node)
		walk = func(node *html.Node) {
			if node.Type == html.ElementNode && attr(node, "data-gosx-live-src") == "/api/transport" {
				t.Errorf("region %s holds the live position readout", attr(region, "data-update-region"))
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				walk(child)
			}
		}
		walk(region)
	}
}

func TestEnginePropsHashIgnoresOnlyVolatileFields(t *testing.T) {
	base := engineProps([]byte(`{"csrf":"masked:a","revision":"r1","sourceRevision":"s1","pattern":"p","audition":"step=1"}`))
	if got := engineProps([]byte(`{"csrf":"masked:b","revision":"r2","sourceRevision":"s2","pattern":"p","audition":"step=9"}`)); got != base {
		t.Error("the token, revisions or page query changed the engine props hash")
	}
	if got := engineProps([]byte(`{"csrf":"masked:a","revision":"r1","sourceRevision":"s1","pattern":"q","audition":"step=1"}`)); got == base {
		t.Error("a changed engine prop left the hash unchanged")
	}
	if engineProps([]byte(`not json`)) == "" || len(base) != 12 {
		t.Errorf("hash %q", base)
	}
}
