package styles

import (
	"encoding/json"
	"os"
	"sort"
	"testing"
)

type recallQuery struct {
	ID       string   `json:"id"`
	Class    string   `json:"class"`
	Query    string   `json:"query"`
	Relevant []string `json:"relevant"`
}

type recallScore struct {
	N      int
	Recall float64 // mean over queries of (relevant found in the top 5) / (relevant)
	MRR    float64 // mean of 1/rank of the first relevant card within the top 20
}

// measureQuerySet scores Recall over the query set, per class and overall.
func measureQuerySet(t testing.TB) (map[string]recallScore, []string) {
	t.Helper()
	data, err := os.ReadFile("testdata/recall-queries.json")
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Queries []recallQuery `json:"queries"`
	}
	if err := json.Unmarshal(data, &set); err != nil {
		t.Fatal(err)
	}
	type sum struct {
		n      int
		recall float64
		rr     float64
	}
	sums := map[string]*sum{"all": {}}
	var misses []string
	for _, q := range set.Queries {
		want := map[string]bool{}
		for _, id := range q.Relevant {
			want[id] = true
		}
		hits, rr := 0, 0.0
		for i, hit := range Recall(q.Query, RecallOptions{Limit: 20}) {
			if !want[hit.Kind+":"+hit.ID] {
				continue
			}
			if i < 5 {
				hits++
			}
			if rr == 0 {
				rr = 1 / float64(i+1)
			}
		}
		recall := float64(hits) / float64(len(q.Relevant))
		if recall < 1 {
			misses = append(misses, q.ID+" "+q.Class+" "+q.Query)
		}
		for _, key := range []string{q.Class, "all"} {
			if sums[key] == nil {
				sums[key] = &sum{}
			}
			sums[key].n++
			sums[key].recall += recall
			sums[key].rr += rr
		}
	}
	out := map[string]recallScore{}
	for key, s := range sums {
		out[key] = recallScore{N: s.n, Recall: s.recall / float64(s.n), MRR: s.rr / float64(s.n)}
	}
	return out, misses
}

// recallFloors are the lowest recall@5 and MRR the ranker may score on the
// query set, per class and overall. Each is the value measured on
// 8 December 2026 over all 90 queries, with 48 cards, minus 0.02.
//
// The floors moved on 8 December 2026 because the catalogue grew from 28 to 48
// cards (11 new styles and 9 new techniques) and the set grew from 60 to 90
// queries. The first 60 queries kept their text; 7 of them gained a relevant
// card among the new ones (at most 4 per query). The 30 new queries (10 name,
// 12 paraphrase, 8 task) were written before the ranker ran on them. Measured
// on the old 60 alone: recall@5 0.981, MRR 0.896; on the new 30 alone: recall@5
// 0.967, MRR 0.868.
//
// The set was written from the card summaries, so many paraphrases reuse a
// card's own words and the set flatters a lexical ranker. A floor may be
// lowered only with a stated reason in the commit that lowers it: a card
// change that removes a word the queries rely on, or a ranker change whose
// gains elsewhere are measured and written down.
var recallFloors = map[string]recallScore{
	"all":        {Recall: 0.956, MRR: 0.866},
	"name":       {Recall: 0.980, MRR: 0.980},
	"paraphrase": {Recall: 0.953, MRR: 0.749},
	"task":       {Recall: 0.929, MRR: 0.908},
}

func TestRecallQuerySet(t *testing.T) {
	scores, misses := measureQuerySet(t)
	var classes []string
	for class := range scores {
		classes = append(classes, class)
	}
	sort.Strings(classes)
	for _, class := range classes {
		s := scores[class]
		t.Logf("%-10s n=%2d recall@5 %.3f MRR %.3f", class, s.N, s.Recall, s.MRR)
	}
	for _, miss := range misses {
		t.Logf("not all relevant cards in the top 5: %s", miss)
	}
	if scores["all"].N != 90 || scores["name"].N != 30 || scores["paraphrase"].N != 37 || scores["task"].N != 23 {
		t.Fatalf("the query set must have 90 queries (30 name, 37 paraphrase, 23 task), got %+v", scores)
	}
	for class, floor := range recallFloors {
		if got := scores[class]; got.Recall < floor.Recall || got.MRR < floor.MRR {
			t.Errorf("%s: recall@5 %.3f (floor %.3f), MRR %.3f (floor %.3f)", class, got.Recall, floor.Recall, got.MRR, floor.MRR)
		}
	}
}
