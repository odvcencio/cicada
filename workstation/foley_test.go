package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFoleyMedia(t *testing.T) {
	for _, c := range []struct {
		query  string
		code   int
		prefix string
	}{
		{"family=horn&format=score&take=3", 200, "cicada 2"},
		{"family=whistle&format=manifest", 200, `{"schema":"cicada.sfx.v1"`},
		{"format=zip&count=17", 400, "choose"},
		{"format=preview&seed=no", 400, "seed"},
		{"format=score&pitch=13", 400, "expected"},
		{"format=wav&material=ice", 400, "unknown"},
		{"format=score&family=other", 400, "unknown"},
	} {
		w := httptest.NewRecorder()
		foleyMedia(w, httptest.NewRequest("GET", foleyMediaPath+"?"+c.query, nil))
		if w.Code != c.code || !strings.HasPrefix(w.Body.String(), c.prefix) {
			t.Errorf("%s: %d %.80s", c.query, w.Code, w.Body.String())
		}
	}
}
