package instrumentpack

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"m31labs.dev/cicada/kernel/voice/sample"
)

func tierTestPCM(frames int, fill float32) []float32 {
	pcm := make([]float32, frames)
	for i := range pcm {
		pcm[i] = fill
	}
	return pcm
}

func tierTestZone(group, layer int, position, count, frames int) sample.Zone {
	return sample.Zone{
		Region:      sample.Region{Left: tierTestPCM(frames, float32(position+1)), SampleRate: 48000, RootKey: 60, Start: 0, End: frames},
		KeyLow:      60,
		KeyHigh:     60,
		VelocityLow: 1,
		VelocityHigh: 127,
		Layer:       uint8(layer),
		Group:       uint8(group),
		Position:    uint8(position),
		Count:       uint8(count),
		Release:     false,
		Gain:        1,
	}
}

func TestSelectTierZonesShedsSecondaryRoundRobinsFirst(t *testing.T) {
	zones := []sample.Zone{
		tierTestZone(1, 64, 0, 4, 100), // primary melody/bass attack
		tierTestZone(1, 64, 1, 4, 100),
		tierTestZone(1, 64, 2, 4, 100),
		tierTestZone(1, 64, 3, 4, 100),
		tierTestZone(2, 110, 1, 4, 80), // accented secondary take: protected
		tierTestZone(2, 110, 0, 4, 80),
		tierTestZone(2, 110, 2, 4, 80), // accented: protected in every tier
		tierTestZone(2, 110, 3, 4, 80),
	}
	release := tierTestZone(1, 64, 0, 1, 50)
	release.Release = true
	zones = append(zones, release)
	sustain := tierTestZone(3, 64, 2, 4, 70)
	sustain.ChokeGroup = 9
	sustain.ChokeSustain = true
	zones = append(zones, sustain)
	silentChoke := tierTestZone(4, 64, 0, 1, 10)
	silentChoke.ChokeGroup = 9
	silentChoke.Gain = 0
	zones = append(zones, silentChoke)

	full, fullStats := SelectTierZones(zones, TierFull)
	live, liveStats := SelectTierZones(zones, TierLive)
	compact, compactStats := SelectTierZones(zones, TierCompact)

	if len(full) != len(zones) {
		t.Fatalf("TierFull kept %d zones, want %d", len(full), len(zones))
	}
	if !(compactStats.PCMBytesAfter < liveStats.PCMBytesAfter && liveStats.PCMBytesAfter < fullStats.PCMBytesAfter) {
		t.Fatalf("resident PCM must shrink compact < live < full, got compact=%d live=%d full=%d",
			compactStats.PCMBytesAfter, liveStats.PCMBytesAfter, fullStats.PCMBytesAfter)
	}
	if compactStats.BeforeBytes != compactStats.PCMBytesBefore || compactStats.AfterBytes != compactStats.PCMBytesAfter {
		t.Fatalf("stats byte aliases disagree: %+v", compactStats)
	}
	// Protected zones survive compaction: release, choke sustain, silent
	// choke command and the accented secondary takes.
	find := func(list []sample.Zone, pred func(sample.Zone) bool) bool {
		for _, z := range list {
			if pred(z) {
				return true
			}
		}
		return false
	}
	if !find(compact, func(z sample.Zone) bool { return z.Release }) {
		t.Error("compact tier shed the release zone")
	}
	if !find(compact, func(z sample.Zone) bool { return z.ChokeSustain && z.ChokeGroup == 9 }) {
		t.Error("compact tier shed the choke-sustain zone")
	}
	if !find(compact, func(z sample.Zone) bool { return z.ChokeGroup == 9 && z.Gain == 0 }) {
		t.Error("compact tier shed the silent choke command")
	}
	accent := 0
	for _, z := range compact {
		if z.Group == 2 {
			accent++
		}
	}
	if accent != 4 {
		t.Errorf("compact tier kept %d accented group-2 zones, want all 4 protected", accent)
	}
	// The primary cycle is renumbered into a complete cycle of one, in
	// compact, and two in live.
	primary := 0
	for _, z := range compact {
		if z.Group == 1 && !z.Release {
			primary++
			if z.Position != 0 || z.Count != 1 {
				t.Errorf("compact primary renumbered to position=%d count=%d, want 0/1", z.Position, z.Count)
			}
		}
	}
	if primary != 1 {
		t.Errorf("compact kept %d primary group-1 attacks, want 1", primary)
	}
	livePrimary := 0
	for _, z := range live {
		if z.Group == 1 && !z.Release {
			livePrimary++
			if z.Count != 2 || z.Position > 1 {
				t.Errorf("live primary renumbered to position=%d count=%d, want a 2-cycle", z.Position, z.Count)
			}
		}
	}
	if livePrimary != 2 {
		t.Errorf("live kept %d primary group-1 attacks, want 2", livePrimary)
	}
	// Input is not mutated.
	if zones[1].Count != 4 {
		t.Errorf("SelectTierZones mutated input zone count to %d", zones[1].Count)
	}
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestBankPrefetcherGatesPlayUntilVerified(t *testing.T) {
	p := NewBankPrefetcher(map[string]string{"a": hashOf("alpha"), "b": hashOf("beta")})
	if p.State() != BankUnready || p.Ready() {
		t.Fatalf("new prefetcher state=%v ready=%v, want unready", p.State(), p.Ready())
	}
	if err := p.RequireReady(); err == nil || !strings.Contains(err.Error(), "unready") {
		t.Fatalf("RequireReady before load = %v, want an unready refusal", err)
	}
	if err := p.Begin(); err != nil {
		t.Fatal(err)
	}
	if p.State() != BankLoading {
		t.Fatalf("after Begin state=%v, want loading", p.State())
	}
	if err := p.LoadBytes("a", []byte("alpha")); err != nil {
		t.Fatal(err)
	}
	if err := p.RequireReady(); err == nil || !strings.Contains(err.Error(), "loading") {
		t.Fatalf("RequireReady mid-load = %v, want a loading refusal", err)
	}
	if err := p.LoadBytes("b", []byte("beta")); err != nil {
		t.Fatal(err)
	}
	if p.State() != BankReady || !p.Ready() {
		t.Fatalf("after all verified state=%v, want ready", p.State())
	}
	if err := p.Guard(); err != nil {
		t.Fatalf("ready bank refused play: %v", err)
	}
}

func TestBankPrefetcherRejectsBadHashAndTruncation(t *testing.T) {
	p := NewBankPrefetcher(map[string]string{"a": hashOf("alpha")})
	if err := p.Begin(); err != nil {
		t.Fatal(err)
	}
	if err := p.Complete("a", hashOf("wrong")); err == nil {
		t.Fatal("a wrong hash was accepted")
	}
	if p.State() != BankError {
		t.Fatalf("after a hash mismatch state=%v, want error", p.State())
	}
	if err := p.RequireReady(); err == nil {
		t.Fatal("an errored bank was allowed to play")
	}

	// A truncated fetch fails its hash check through Prefetch.
	p2 := NewBankPrefetcher(map[string]string{"a": hashOf("alpha"), "b": hashOf("beta")})
	err := p2.Prefetch(func(id string) ([]byte, error) {
		if id == "b" {
			return []byte("bet"), nil // truncated
		}
		return []byte("alpha"), nil
	})
	if err == nil {
		t.Fatal("truncated sample was accepted by Prefetch")
	}
	if p2.State() != BankError {
		t.Fatalf("after truncation state=%v, want error", p2.State())
	}
}
