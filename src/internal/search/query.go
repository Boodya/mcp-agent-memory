package search

import (
	"strings"

	"github.com/Boodya/mcp-agent-memory/internal/analyzer"
)

// Variant is one alternative of a query ("a b | c d").
type Variant struct {
	Terms   []string   // stems of plain words
	Phrases [][]string // stemmed token sequences of "quoted phrases"
	Exclude []string   // stems of -excluded words
	Raw     []string   // normalized unstemmed words, for the trigram stage
}

func (v Variant) empty() bool { return len(v.Terms) == 0 && len(v.Phrases) == 0 }

// allStems returns every positive stem of the variant (terms and phrase words).
func (v Variant) allStems() []string {
	out := append([]string{}, v.Terms...)
	for _, p := range v.Phrases {
		out = append(out, p...)
	}
	return out
}

// ParseQuery splits q into variants on '|', handling "phrases" and -exclusions.
func ParseQuery(q string) []Variant {
	var out []Variant
	for _, part := range splitVariants(q) {
		if v := parseVariant(part); !v.empty() {
			out = append(out, v)
		}
	}
	return out
}

func splitVariants(q string) []string {
	var parts []string
	var sb strings.Builder
	inQuote := false
	for _, r := range q {
		switch {
		case r == '"':
			inQuote = !inQuote
			sb.WriteRune(r)
		case r == '|' && !inQuote:
			parts = append(parts, sb.String())
			sb.Reset()
		default:
			sb.WriteRune(r)
		}
	}
	return append(parts, sb.String())
}

func parseVariant(s string) Variant {
	var v Variant
	var plain strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); {
		switch {
		case rs[i] == '"':
			j := i + 1
			for j < len(rs) && rs[j] != '"' {
				j++
			}
			var stems []string
			for _, t := range analyzer.Tokenize(string(rs[i+1 : j])) {
				if !t.Part {
					stems = append(stems, t.Stem)
				}
			}
			if len(stems) > 0 {
				v.Phrases = append(v.Phrases, stems)
			}
			i = j + 1
		case rs[i] == '-' && (i == 0 || rs[i-1] == ' ') && i+1 < len(rs) && rs[i+1] != ' ':
			j := i + 1
			for j < len(rs) && rs[j] != ' ' {
				j++
			}
			v.Exclude = append(v.Exclude, analyzer.Terms(string(rs[i+1:j]))...)
			i = j
		default:
			plain.WriteRune(rs[i])
			i++
		}
	}
	text := plain.String()
	v.Terms = analyzer.Terms(text)
	seen := map[string]bool{}
	for _, t := range analyzer.Tokenize(text) {
		if !t.Stop && !t.Part && len([]rune(t.Norm)) >= 3 && !seen[t.Norm] {
			seen[t.Norm] = true
			v.Raw = append(v.Raw, t.Norm)
		}
	}
	return v
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func phraseExpr(p []string) string {
	q := make([]string, len(p))
	for i, w := range p {
		q[i] = strings.ReplaceAll(w, `"`, `""`)
	}
	return `"` + strings.Join(q, " ") + `"`
}

// ftsExpr renders a variant as an FTS5 expression. The last term gets a prefix match.
func ftsExpr(v Variant, terms []string, op string) string {
	var parts []string
	for i, t := range terms {
		e := quote(t)
		if i == len(terms)-1 {
			e += "*"
		}
		parts = append(parts, e)
	}
	for _, p := range v.Phrases {
		parts = append(parts, phraseExpr(p))
	}
	if len(parts) == 0 {
		return ""
	}
	return "(" + strings.Join(parts, " "+op+" ") + ")"
}

func joinVariants(exprs []string) string {
	var nonEmpty []string
	for _, e := range exprs {
		if e != "" {
			nonEmpty = append(nonEmpty, e)
		}
	}
	return strings.Join(nonEmpty, " OR ")
}
