package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestShellPanesFollowTheLayoutCookie(t *testing.T) {
	for _, test := range []struct {
		cookie                string
		library, code, detail bool
	}{
		{"", true, false, true},
		{"10", true, false, true},
		{"11", true, true, true},
		{"01", false, true, true},
		{"00", false, false, true},
		{"010", false, true, false},
		{"0101", false, true, false},
		{"1110", true, true, true},
		{"00000", true, false, true},
		{"111", true, true, true},
		{"1", true, false, true},
		{"abc", true, false, true},
	} {
		r := httptest.NewRequest(http.MethodGet, "/studio", nil)
		if test.cookie != "" {
			r.AddCookie(&http.Cookie{Name: "cicada_panes", Value: test.cookie})
		}
		if library, code := shellPanes(r); library != test.library || code != test.code {
			t.Errorf("cookie %q: library %v code %v, want %v %v", test.cookie, library, code, test.library, test.code)
		}
		if split := shellCodeSplit(r); split != (test.cookie == "0101") {
			t.Errorf("cookie %q: split view %v", test.cookie, split)
		}
		if detail := shellDetailOpen(r); detail != test.detail {
			t.Errorf("cookie %q: detail %v, want %v", test.cookie, detail, test.detail)
		}
	}
}
