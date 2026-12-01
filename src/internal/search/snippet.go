package search

import (
	"strings"

	"github.com/Boodya/mcp-agent-memory/internal/analyzer"
)

const snippetLen = 160

// snippet returns a ~160 character window of text around the densest cluster
// of words matching stems (stemmed) or raws (substrings).
func snippet(text string, stems, raws []string) string {
	runes := []rune(text)
	if len(runes) == 0 {
		return ""
	}
	byteToRune := make([]int, len(text)+1)
	ri := 0
	for bi := range text {
		byteToRune[bi] = ri
		ri++
	}
	byteToRune[len(text)] = len(runes)

	stemSet := map[string]bool{}
	for _, s := range stems {
		stemSet[s] = true
	}
	var marks []int
	for _, t := range analyzer.Tokenize(text) {
		if t.Part {
			continue
		}
		hit := stemSet[t.Stem]
		if !hit {
			for s := range stemSet {
				if len([]rune(s)) >= 3 && strings.HasPrefix(t.Stem, s) {
					hit = true
					break
				}
			}
		}
		if !hit {
			for _, r := range raws {
				if strings.Contains(t.Norm, r) {
					hit = true
					break
				}
			}
		}
		if hit {
			marks = append(marks, byteToRune[t.Start])
		}
	}

	start := 0
	if len(marks) > 0 {
		bestCount := 0
		for _, m := range marks {
			c := 0
			for _, o := range marks {
				if o >= m && o < m+snippetLen-30 {
					c++
				}
			}
			if c > bestCount {
				bestCount, start = c, m
			}
		}
		start = max(0, start-25)
		for k := 0; k < 20 && start > 0 && !isSpace(runes[start-1]); k++ {
			start--
		}
	}
	end := min(len(runes), start+snippetLen)
	for k := 0; k < 15 && end < len(runes) && !isSpace(runes[end]); k++ {
		end++
	}
	out := strings.Join(strings.Fields(string(runes[start:end])), " ")
	if start == 0 {
		out = strings.TrimLeft(out, "#-*> ")
	} else {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

func isSpace(r rune) bool { return r == ' ' || r == '\n' || r == '\t' || r == '\r' }
