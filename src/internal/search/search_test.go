package search

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

type goldenFile struct {
	Notes []struct {
		Path    string   `json:"path"`
		Type    string   `json:"type"`
		Summary string   `json:"summary"`
		Tags    []string `json:"tags"`
		Aliases []string `json:"aliases"`
		Body    string   `json:"body"`
	} `json:"notes"`
	Queries []struct {
		Q       string `json:"q"`
		Expect  string `json:"expect"`
		Not     string `json:"not"`
		Approx  bool   `json:"approx"`
		AnyRank bool   `json:"anyRank"`
	} `json:"queries"`
}

func loadGolden(t *testing.T) (*store.Store, *Engine, goldenFile) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var g goldenFile
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for _, n := range g.Notes {
		if _, _, err := s.Put(context.Background(), store.PutParams{
			Path: n.Path, Type: n.Type, Summary: n.Summary, Tags: n.Tags, Aliases: n.Aliases, Body: n.Body,
		}); err != nil {
			t.Fatalf("%s: %v", n.Path, err)
		}
	}
	return s, New(s), g
}

// TestGolden is the search quality gate: Recall@5, MRR and zero-result rate
// must not regress when the analyzer, weights or stages are changed.
func TestGolden(t *testing.T) {
	_, eng, g := loadGolden(t)
	var recall, mrr float64
	zero := 0
	for _, q := range g.Queries {
		res, err := eng.Search(context.Background(), Params{Query: q.Q, Limit: 5})
		if err != nil {
			t.Fatalf("%q: %v", q.Q, err)
		}
		if len(res.Hits) == 0 {
			zero++
		}
		rank := 0
		for i, h := range res.Hits {
			if h.Path == q.Not {
				t.Errorf("%q: excluded note %s returned", q.Q, q.Not)
			}
			if h.Path == q.Expect && rank == 0 {
				rank = i + 1
			}
		}
		if rank == 0 {
			t.Errorf("%q: %s not in top 5 (stage %d): %+v", q.Q, q.Expect, res.Stage, res.Hits)
			continue
		}
		recall++
		mrr += 1 / float64(rank)
		if !q.AnyRank && rank != 1 {
			t.Logf("%q: expected at rank 1, got %d (stage %d)", q.Q, rank, res.Stage)
		}
		if q.Approx && !res.Approx {
			t.Errorf("%q: expected approx result", q.Q)
		}
	}
	n := float64(len(g.Queries))
	t.Logf("Recall@5=%.2f MRR=%.2f zero=%d/%d", recall/n, mrr/n, zero, len(g.Queries))
	if recall/n < 1.0 || mrr/n < 0.9 || zero != 0 {
		t.Fatalf("quality gate failed: recall=%.2f mrr=%.2f zero=%d", recall/n, mrr/n, zero)
	}
}

func TestDidYouMean(t *testing.T) {
	_, eng, _ := loadGolden(t)
	res, err := eng.Search(context.Background(), Params{Query: "azrue", Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.DidYouMean) == 0 || res.DidYouMean[0] != "azure" {
		t.Fatalf("did you mean: %v (stage %d)", res.DidYouMean, res.Stage)
	}
}

func TestFiltersAndDiversity(t *testing.T) {
	_, eng, _ := loadGolden(t)
	res, err := eng.Search(context.Background(), Params{Query: "azure", Filter: store.Filter{Type: "idea"}, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 1 || res.Hits[0].Path != "/ideas/bookshop-app.md" {
		t.Fatalf("type filter: %+v", res.Hits)
	}
	res, _ = eng.Search(context.Background(), Params{Query: "azure", Limit: 15})
	per := map[string]int{}
	for _, h := range res.Hits {
		per[h.Path]++
		if per[h.Path] > maxPerNote {
			t.Fatalf("more than %d hits from %s", maxPerNote, h.Path)
		}
	}
}

func TestSimilar(t *testing.T) {
	s, eng, _ := loadGolden(t)
	n := &store.Note{ID: "x", Path: "/topics/azure-func.md", Title: "Azure Functions", Summary: "Azure Functions планы и вебхуки"}
	sim, err := eng.Similar(context.Background(), n, 0.25)
	if err != nil || len(sim) == 0 || sim[0].Path != "/topics/azure-functions.md" {
		t.Fatalf("%+v %v", sim, err)
	}
	_ = s
}
