package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestFoleyPostControls(t *testing.T) {
	post := url.Values{
		"family": {"horn"}, "material": {"metal"}, "seed": {"73"},
		"pitch": {"-3"}, "length": {"118"}, "texture": {"64"},
		"spread": {"27"}, "take": {"5"}, "count": {"8"},
	}
	a, err := parseFoley(post)
	if err != nil {
		t.Fatal(err)
	}
	if a.Family != "horn" || a.Material != "metal" || a.Seed != 73 || a.Pitch != -3 || a.Length != 118 || a.Texture != 64 || a.Spread != 27 || a.take != 5 || a.count != 8 {
		t.Fatalf("POST controls were not used: %+v", a)
	}
}

func TestFoleyPostRejectsInvalidControls(t *testing.T) {
	for _, post := range []url.Values{
		{"family": {"horn"}, "seed": {"not-a-number"}},
		{"family": {"horn"}, "take": {"17"}},
		{"family": {"horn"}, "pitch": {"13"}},
		{"family": {"missing"}},
	} {
		if _, err := parseFoley(post); err == nil {
			t.Errorf("accepted invalid POST controls: %v", post)
		}
	}
}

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
