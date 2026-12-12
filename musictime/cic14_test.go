package musictime

import (
	"errors"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/seq"
)

func TestCIC14ExactDecimalDivisions(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int64
	}{
		{"1/8t", 320},
		{"1/8T", 320},
		{"1/8.", 720},
		{"1/10", 384},
		{"1/3840", 1},
		{"3/16", 720},
		{"1/1.", 5760},
		{"3/2", 5760},
	} {
		got, err := MusicalTicks(seq.MeterMap{}, tc.value, false)
		if err != nil || got != tc.want {
			t.Errorf("MusicalTicks(%q) = %d, %v; want %d", tc.value, got, err, tc.want)
		}
	}
	for _, tc := range []struct{ value, want string }{
		{"1/8t", "1/12"},
		{"1/8T", "1/12"},
		{"1/8.", "3/16"},
		{"1/3840", "1/3840"},
	} {
		r, err := ParseDivision(tc.value)
		if err != nil || r.String() != tc.want {
			t.Errorf("ParseDivision(%q) = %v, %v; want %s", tc.value, r, err, tc.want)
		}
	}
}

func TestCIC14DivisionRejectionsAndOverflow(t *testing.T) {
	// Syntax the exact decimal parser refuses outright.
	for _, value := range []string{"", "1/", "/8", "1/8tt", "1/8t.", "1/8..", "-1/8", "1/-8", "0x1/8", "1/0x8", "1_0/16", "1.5/8", "1/0"} {
		if _, err := ParseDivision(value); err == nil {
			t.Errorf("ParseDivision(%q) accepted", value)
		}
	}
	// Well-formed divisions the arrangement tick bounds refuse: a zero
	// duration, a non-integer tick count, or more than 2^53-1 ticks.
	for _, value := range []string{"0/8", "1/7", "999999999999999999999999999999999/1", "1/999999999999999999999999999999999"} {
		if _, err := MusicalTicks(seq.MeterMap{}, value, false); err == nil {
			t.Errorf("MusicalTicks(%q) accepted", value)
		}
	}
	// Huge equal components reduce exactly without int64 overflow.
	r, err := ParseDivision("9007199254740992/9007199254740992")
	if err != nil || r.String() != "1/1" {
		t.Errorf("huge equal division = %v, %v; want 1/1", r, err)
	}
}

func TestCIC14AmbiguousLeadingZeroDivision(t *testing.T) {
	for _, tc := range []struct{ value, legacy, decimal string }{
		{"1/010", "1/8", "1/10"},
		{"01/8", "1/8", "1/8"},
		{"010/16", "1/2", "5/8"},
		{"1/010t", "1/8t", "1/10t"},
		{"1/08", "", "1/8"},
	} {
		_, err := MusicalTicks(seq.MeterMap{}, tc.value, false)
		if err == nil {
			t.Fatalf("MusicalTicks(%q) accepted ambiguous leading zero", tc.value)
		}
		var amb *AmbiguousDivisionError
		if !errors.As(err, &amb) {
			t.Fatalf("MusicalTicks(%q) error %T %v is not AmbiguousDivisionError", tc.value, err, err)
		}
		if amb.LegacyRewrite != tc.legacy || amb.DecimalRewrite != tc.decimal {
			t.Errorf("%q: legacy %q decimal %q; want %q / %q", tc.value, amb.LegacyRewrite, amb.DecimalRewrite, tc.legacy, tc.decimal)
		}
		if !strings.Contains(err.Error(), tc.decimal) || tc.legacy != "" && !strings.Contains(err.Error(), tc.legacy) {
			t.Errorf("%q: error %q does not offer the rewrites", tc.value, err)
		}
	}
	// 1/010 was 480 arrangement ticks under big.Rat octal; 1/8 keeps them.
	got, err := MusicalTicks(seq.MeterMap{}, "1/8", false)
	if err != nil || got != 480 {
		t.Errorf("legacy rewrite 1/8 = %d, %v; want 480", got, err)
	}
	if _, err := ParseDivision("1/010"); err == nil {
		t.Error("ParseDivision accepted 1/010")
	}
}
