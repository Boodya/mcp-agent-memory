// Package search implements staged full-text search over note chunks.
package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/analyzer"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

const (
	candidateLimit = 50
	maxPerNote     = 2
	// MaxLimit is the largest page a caller may request.
	MaxLimit = 15
	// DefaultLimit is used when no limit is given.
	DefaultLimit = 5
)

// Engine searches a store.
type Engine struct {
	db *sql.DB
}

// New creates an engine over s.
func New(s *store.Store) *Engine { return &Engine{db: s.DB()} }

// Params is a search request.
type Params struct {
	Query  string
	Filter store.Filter
	Limit  int
	Now    time.Time // defaults to time.Now()
}

// Hit is one search result.
type Hit struct {
	Path    string
	Anchor  string
	Type    string
	Updated time.Time
	Snippet string
	Score   float64
	Stage   int
}

// Result is the outcome of a search.
type Result struct {
	Hits       []Hit
	Stage      int // deepest stage that contributed hits (0 when empty)
	Approx     bool
	DidYouMean []string
	StagesRun  int
}

type cand struct {
	id      int64
	noteID  string
	path    string
	typ     string
	anchor  string
	heading string
	text    string
	title   string
	summary string
	aliases string
	tags    string
	updated int64
	raw     float64
	stage   int
}

// Search runs the staged search described in docs/mcp-memory-tools-and-search.md.
func (e *Engine) Search(ctx context.Context, p Params) (Result, error) {
	var res Result
	if p.Limit <= 0 {
		p.Limit = DefaultLimit
	}
	if p.Limit > MaxLimit {
		p.Limit = MaxLimit
	}
	if p.Now.IsZero() {
		p.Now = time.Now()
	}
	variants := ParseQuery(p.Query)
	if len(variants) == 0 {
		return res, nil
	}
	var exclude []string
	var terms []string
	for _, v := range variants {
		exclude = append(exclude, v.Exclude...)
		terms = append(terms, v.allStems()...)
	}

	seen := map[int64]bool{}
	var ranked []Hit
	var rankedCands []cand
	addStage := func(stage int, cs []cand, hlTerms, hlRaw []string) {
		var fresh []cand
		for _, c := range cs {
			if !seen[c.id] && !hasAny(c, exclude) {
				seen[c.id] = true
				fresh = append(fresh, c)
			}
		}
		scores := make(map[int64]float64, len(fresh))
		for _, c := range fresh {
			scores[c.id] = score(c, variants, p.Now)
		}
		sort.SliceStable(fresh, func(i, j int) bool { return scores[fresh[i].id] > scores[fresh[j].id] })
		for _, c := range fresh {
			ranked = append(ranked, Hit{
				Path: c.path, Anchor: c.anchor, Type: c.typ, Updated: time.Unix(c.updated, 0),
				Snippet: snippet(c.text, hlTerms, hlRaw), Score: scores[c.id], Stage: stage,
			})
			rankedCands = append(rankedCands, c)
		}
	}
	enough := func() bool { return len(diversify(ranked, p.Limit)) >= p.Limit }

	lastExpr := ""
	runFTS := func(stage int, exprs []string, hl []string) error {
		expr := joinVariants(exprs)
		if expr == "" || expr == lastExpr {
			return nil
		}
		lastExpr = expr
		res.StagesRun = stage
		cs, err := e.queryCandidates(ctx, "chunks_fts", "bm25(chunks_fts, 10, 6, 4, 1, 8, 8)", expr, p.Filter)
		if err != nil {
			return err
		}
		addStage(stage, cs, hl, nil)
		return nil
	}

	// Stage 1: all words (AND).
	var s1, s3 []string
	for _, v := range variants {
		s1 = append(s1, ftsExpr(v, v.Terms, "AND"))
		s3 = append(s3, ftsExpr(v, v.Terms, "OR"))
	}
	if err := runFTS(1, s1, terms); err != nil {
		return res, err
	}

	// Stage 2: drop words that cannot match or are the most common.
	if !enough() {
		var s2 []string
		for _, v := range variants {
			s2 = append(s2, ftsExpr(v, e.rarest(ctx, v.Terms), "AND"))
		}
		if err := runFTS(2, s2, terms); err != nil {
			return res, err
		}
	}
	// Stage 3: any word (OR); BM25 and coverage sort it out.
	if !enough() {
		if err := runFTS(3, s3, terms); err != nil {
			return res, err
		}
	}
	// Stage 4: trigram substring search on raw text.
	if !enough() {
		var tri []string
		var raws []string
		for _, v := range variants {
			if len(v.Raw) == 0 {
				continue
			}
			q := make([]string, len(v.Raw))
			for i, r := range v.Raw {
				q[i] = quote(r)
			}
			tri = append(tri, "("+strings.Join(q, " AND ")+")")
			raws = append(raws, v.Raw...)
		}
		if expr := joinVariants(tri); expr != "" {
			res.StagesRun = 4
			cs, err := e.queryCandidates(ctx, "chunks_tri", "bm25(chunks_tri)", expr, p.Filter)
			if err != nil {
				return res, err
			}
			addStage(4, cs, nil, raws)
		}
	}
	// Stage 5: fix typos against the index vocabulary and retry.
	var fixes []string
	if !enough() {
		var s5 []string
		for _, v := range variants {
			fixed, changed := e.fuzzy(ctx, v.Terms)
			if !changed {
				continue
			}
			s5 = append(s5, ftsExpr(v, fixed, "AND"))
			fixes = append(fixes, fixed...)
		}
		if len(s5) > 0 {
			lastExpr = ""
			if err := runFTS(5, s5, append(append([]string{}, terms...), fixes...)); err != nil {
				return res, err
			}
		}
	}

	res.Hits = diversify(ranked, p.Limit)
	for _, h := range res.Hits {
		res.Stage = max(res.Stage, h.Stage)
	}
	res.Approx = res.Stage >= 3
	if res.Stage >= 4 {
		res.DidYouMean = surfaceForms(fixes, variants, rankedCands)
	}
	return res, nil
}

func (e *Engine) queryCandidates(ctx context.Context, table, rankExpr, match string, f store.Filter) ([]cand, error) {
	where, args := f.Where()
	q := `SELECT c.id, c.note_id, n.path, n.type, c.anchor, c.heading_path, c.text, n.title, n.summary, n.aliases,
	        COALESCE((SELECT group_concat(tag, ' ') FROM note_tags WHERE note_id=n.id), ''), n.updated_at, ` + rankExpr + `
	      FROM ` + table + ` JOIN chunks c ON c.id=` + table + `.rowid JOIN notes n ON n.id=c.note_id
	      WHERE ` + table + ` MATCH ? AND ` + where + ` ORDER BY ` + rankExpr + ` LIMIT ?`
	rows, err := e.db.QueryContext(ctx, q, append(append([]any{match}, args...), candidateLimit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.noteID, &c.path, &c.typ, &c.anchor, &c.heading, &c.text, &c.title, &c.summary,
			&c.aliases, &c.tags, &c.updated, &c.raw); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// df returns how many chunks contain term (prefix match when prefix is set).
func (e *Engine) df(ctx context.Context, term string, prefix bool) int {
	var n sql.NullInt64
	if prefix {
		_ = e.db.QueryRowContext(ctx, `SELECT SUM(doc) FROM chunks_vocab WHERE term>=? AND term<?`, term, term+"\U0010FFFF").Scan(&n)
	} else {
		_ = e.db.QueryRowContext(ctx, `SELECT doc FROM chunks_vocab WHERE term=?`, term).Scan(&n)
	}
	return int(n.Int64)
}

// rarest drops terms that match nothing; if all match, drops the most frequent one.
func (e *Engine) rarest(ctx context.Context, terms []string) []string {
	if len(terms) < 2 {
		return terms
	}
	dfs := make([]int, len(terms))
	var keep []string
	dropped := false
	for i, t := range terms {
		dfs[i] = e.df(ctx, t, i == len(terms)-1)
		if dfs[i] > 0 {
			keep = append(keep, t)
		} else {
			dropped = true
		}
	}
	if !dropped {
		worst := 0
		for i := range dfs {
			if dfs[i] > dfs[worst] {
				worst = i
			}
		}
		keep = nil
		for i, t := range terms {
			if i != worst {
				keep = append(keep, t)
			}
		}
	}
	return keep
}

// fuzzy replaces terms missing from the index with the closest vocabulary term.
func (e *Engine) fuzzy(ctx context.Context, terms []string) ([]string, bool) {
	out := append([]string{}, terms...)
	changed := false
	for i, t := range terms {
		if e.df(ctx, t, i == len(terms)-1) > 0 {
			continue
		}
		n := len([]rune(t))
		maxDist := 0
		switch {
		case n >= 7:
			maxDist = 2
		case n >= 4:
			maxDist = 1
		}
		if maxDist == 0 {
			continue
		}
		rows, err := e.db.QueryContext(ctx, `SELECT term, doc FROM chunks_vocab WHERE length(term) BETWEEN ? AND ?`, n-maxDist, n+maxDist)
		if err != nil {
			continue
		}
		best, bestDist, bestDoc := "", maxDist+1, 0
		for rows.Next() {
			var term string
			var doc int
			if rows.Scan(&term, &doc) != nil {
				continue
			}
			if d := levenshtein(t, term, maxDist); d < bestDist || (d == bestDist && doc > bestDoc) {
				best, bestDist, bestDoc = term, d, doc
			}
		}
		rows.Close()
		if best != "" && bestDist <= maxDist {
			out[i] = best
			changed = true
		}
	}
	return out, changed
}

// levenshtein is the optimal-string-alignment distance (a transposition costs 1).
// It returns max+1 as soon as the distance is known to exceed max.
func levenshtein(a, b string, max int) int {
	ra, rb := []rune(a), []rune(b)
	if abs(len(ra)-len(rb)) > max {
		return max + 1
	}
	d := make([][]int, len(ra)+1)
	for i := range d {
		d[i] = make([]int, len(rb)+1)
		d[i][0] = i
	}
	for j := 0; j <= len(rb); j++ {
		d[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ra)][len(rb)]
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func hasAny(c cand, exclude []string) bool {
	if len(exclude) == 0 {
		return false
	}
	set := stemSet(c.title + " " + c.heading + " " + c.text)
	for _, x := range exclude {
		if set[x] {
			return true
		}
	}
	return false
}

func stemSet(text string) map[string]bool {
	m := map[string]bool{}
	for _, t := range analyzer.Tokenize(text) {
		m[t.Stem] = true
	}
	return m
}

// score combines BM25 with light application-level boosts.
func score(c cand, variants []Variant, now time.Time) float64 {
	base := -c.raw
	if base < 1e-4 {
		base = 1e-4
	}
	best := 0.0
	ci := analyzeCand(c)
	for _, v := range variants {
		if m := base * variantMultiplier(ci, v); m > best {
			best = m
		}
	}
	age := now.Sub(time.Unix(c.updated, 0)).Hours() / 24
	if age < 0 {
		age = 0
	}
	best *= 1 + 0.15*math.Exp(-math.Ln2*age/90)
	if c.typ == "profile" || c.typ == "project" {
		best *= 1.1
	}
	return best
}

// candInfo is the analyzed text of a candidate, computed once and shared by all query variants.
type candInfo struct {
	body, meta, titleSet map[string]bool
	seq                  []string
}

func analyzeCand(c cand) candInfo {
	textToks := analyzer.Tokenize(c.heading + " " + c.text)
	ci := candInfo{body: map[string]bool{}, seq: make([]string, 0, len(textToks))}
	for _, t := range textToks {
		ci.body[t.Stem] = true
		if !t.Part {
			ci.seq = append(ci.seq, t.Stem)
		}
	}
	ci.meta = stemSet(c.title + " " + c.path + " " + c.summary + " " + c.tags + " " + aliasText(c.aliases))
	ci.titleSet = stemSet(c.title + " " + strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(c.path))
	return ci
}

func variantMultiplier(ci candInfo, v Variant) float64 {
	terms := v.allStems()
	if len(terms) == 0 {
		return 1
	}
	body, meta, titleSet, seq := ci.body, ci.meta, ci.titleSet, ci.seq
	covered, inTitle := 0, 0
	for _, t := range terms {
		if body[t] || meta[t] {
			covered++
		}
		if titleSet[t] {
			inTitle++
		}
	}
	mult := 0.6 + 0.8*float64(covered)/float64(len(terms))
	if len(v.Terms) >= 2 && windowHas(seq, v.Terms, len(v.Terms)+2) {
		mult *= 1.25
	}
	if inTitle == len(terms) {
		mult *= 1.6
	}
	return mult
}

func aliasText(js string) string {
	var a []string
	_ = json.Unmarshal([]byte(js), &a)
	return strings.Join(a, " ")
}

// windowHas reports whether some window of size w in seq contains all terms.
func windowHas(seq, terms []string, w int) bool {
	need := map[string]bool{}
	for _, t := range terms {
		need[t] = true
	}
	for i := range seq {
		end := min(i+w, len(seq))
		got := map[string]bool{}
		for _, s := range seq[i:end] {
			if need[s] {
				got[s] = true
			}
		}
		if len(got) == len(need) {
			return true
		}
	}
	return false
}

// diversify keeps at most maxPerNote hits per note and at most limit overall.
func diversify(hits []Hit, limit int) []Hit {
	per := map[string]int{}
	var out []Hit
	for _, h := range hits {
		if per[h.Path] >= maxPerNote {
			continue
		}
		per[h.Path]++
		out = append(out, h)
		if len(out) == limit {
			break
		}
	}
	return out
}

// surfaceForms maps corrected stems back to readable words found in the top hits.
func surfaceForms(fixes []string, variants []Variant, cands []cand) []string {
	orig := map[string]bool{}
	for _, v := range variants {
		for _, t := range v.Terms {
			orig[t] = true
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range fixes {
		if orig[f] || seen[f] {
			continue
		}
		seen[f] = true
		for _, c := range cands {
			found := ""
			for _, t := range analyzer.Tokenize(c.text) {
				if t.Stem == f && !t.Part {
					found = t.Norm
					break
				}
			}
			if found != "" {
				out = append(out, found)
				break
			}
		}
	}
	return out
}
