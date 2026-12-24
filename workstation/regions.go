package main

import (
	"crypto/sha256"
	"encoding/hex"
	"html"
	"strings"
)

// Update regions are the parts of the /studio shell that an edit response
// patches in place. Each is a wrapper
//
//	<div id="update-<id>" class="update-region" data-update-region="<id>"
//	     data-region-digest="…" data-region-revision="…">
//	  <div class="update-region__body">…</div>
//	</div>
//
// with exactly one element child, because GoSX's patch receiver patches the
// first element child of the element it finds by id. The digest names the
// body's content, so the browser can say what it shows and the server can
// answer "unchanged" instead of sending the same HTML again.

// regionBlankedFields are the hidden inputs whose values change on every
// render or every save without changing what the region shows: the CSRF token
// is masked again for each response, and the revision and generation fields
// advance under rule R1. Other changes alter the digest.
var regionBlankedFields = map[string]bool{"csrf_token": true, "revision": true, "source_revision": true, "generation": true, "fileRevision": true, "diskRevision": true}

func regionBody(content string) string {
	return `<div class="update-region__body">` + content + `</div>`
}

func regionWrapper(id, digest, revision, sourceRevision, body string) string {
	return `<div id="update-` + id + `" class="update-region" data-update-region="` + id + `" data-region-digest="` + digest + `" data-region-revision="` + html.EscapeString(revision) + `" data-region-source-revision="` + html.EscapeString(sourceRevision) + `">` + body + `</div>`
}

// regionDigest is the first 16 hex digits of the SHA-256 of a region body
// with the values of the blanked hidden inputs removed.
func regionDigest(body string) string {
	// Convert once rather than allocating a new byte slice for every text and
	// input fragment in a large region.
	content := []byte(body)
	sum := sha256.New()
	position := 0
	for search := 0; ; {
		relative := strings.Index(body[search:], "<input")
		if relative < 0 {
			break
		}
		start := search + relative
		end := strings.IndexByte(body[start:], '>')
		if end < 0 {
			break
		}
		end += start + 1
		_, _ = sum.Write(content[position:start])
		valueStart, valueEnd, blank := regionBlankValue(body[start:end])
		if blank {
			_, _ = sum.Write(content[start : start+valueStart])
			_, _ = sum.Write(content[start+valueEnd : end])
		} else {
			_, _ = sum.Write(content[start:end])
		}
		position = end
		search = end
	}
	_, _ = sum.Write(content[position:])
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

// blankRevisionInput empties the value of a hidden input named in
// regionBlankedFields. Every other tag is returned unchanged.
func blankRevisionInput(tag string) string {
	start, end, blank := regionBlankValue(tag)
	if !blank {
		return tag
	}
	return tag[:start] + tag[end:]
}

// regionBlankValue reports the value's half-open byte range within a tag.
// Keeping the operation as indexes lets regionDigest hash the unchanged tag
// spans without constructing a replacement string.
func regionBlankValue(tag string) (int, int, bool) {
	if len(tag) > 6 && tag[6] != ' ' && tag[6] != '\t' && tag[6] != '\n' && tag[6] != '/' && tag[6] != '>' {
		return 0, 0, false // <inputmode…> or another element name
	}
	// Avoid parsing attributes for the overwhelmingly common non-revision
	// controls in large piano-roll regions.
	if !strings.Contains(tag, `name="csrf_token"`) &&
		!strings.Contains(tag, `name="revision"`) &&
		!strings.Contains(tag, `name="source_revision"`) &&
		!strings.Contains(tag, `name="generation"`) &&
		!strings.Contains(tag, `name="fileRevision"`) &&
		!strings.Contains(tag, `name="diskRevision"`) {
		return 0, 0, false
	}
	typeName, _ := regionAttr(tag, "type")
	name, _ := regionAttr(tag, "name")
	if !strings.EqualFold(typeName, "hidden") || !regionBlankedFields[name] {
		return 0, 0, false
	}
	at := strings.Index(tag, ` value="`)
	if at < 0 {
		return 0, 0, false
	}
	close := strings.IndexByte(tag[at+8:], '"')
	if close < 0 {
		return 0, 0, false
	}
	return at + 8, at + 8 + close, true
}

// regionAttr finds an attribute using the same first-value and quoting rules
// as htmlAttrs, but without allocating a map for the two fields digesting uses.
func regionAttr(tag, wanted string) (string, bool) {
	rest := tag
	for {
		eq := strings.Index(rest, `="`)
		if eq < 0 {
			return "", false
		}
		name := rest[:eq]
		if space := strings.LastIndexAny(name, " \t\n"); space >= 0 {
			name = name[space+1:]
		}
		close := strings.IndexByte(rest[eq+2:], '"')
		if close < 0 {
			return "", false
		}
		if name == wanted {
			return rest[eq+2 : eq+2+close], true
		}
		rest = rest[eq+2+close+1:]
	}
}

// htmlAttrs reads the double-quoted attributes of one start tag. GoSX writes
// every attribute value double-quoted and escaped, so a quote never appears
// inside a value.
func htmlAttrs(tag string) map[string]string {
	attrs := map[string]string{}
	rest := tag
	for {
		eq := strings.Index(rest, `="`)
		if eq < 0 {
			return attrs
		}
		name := rest[:eq]
		if space := strings.LastIndexAny(name, " \t\n"); space >= 0 {
			name = name[space+1:]
		}
		close := strings.IndexByte(rest[eq+2:], '"')
		if close < 0 {
			return attrs
		}
		if _, seen := attrs[name]; !seen {
			attrs[name] = rest[eq+2 : eq+2+close]
		}
		rest = rest[eq+2+close+1:]
	}
}
