package memory

import "strings"

// Diff compares two texts line by line: "-" removed, "+" added, " " context,
// "…" for skipped unchanged lines. Empty when the texts are equal.
func Diff(before, after string) string {
	if before == after {
		return ""
	}
	a := strings.Split(strings.TrimRight(before, "\n"), "\n")
	b := strings.Split(strings.TrimRight(after, "\n"), "\n")
	// lcs[i][j] is the common length of a[i:] and b[j:]. Notes are at most 20 KB.
	lcs := make([][]int32, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int32, len(b)+1)
	}
	// Very long texts of tiny lines would need too much memory: show them whole.
	if len(a)*len(b) <= 4_000_000 {
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i] == b[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
	}
	var ops []string
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			ops = append(ops, " "+a[i])
			i, j = i+1, j+1
		case j >= len(b) || (i < len(a) && lcs[i+1][j] >= lcs[i][j+1]):
			ops = append(ops, "-"+a[i])
			i++
		default:
			ops = append(ops, "+"+b[j])
			j++
		}
	}
	keep := make([]bool, len(ops))
	for k, op := range ops {
		if op[0] != ' ' {
			for x := max(0, k-1); x <= min(len(ops)-1, k+1); x++ {
				keep[x] = true
			}
		}
	}
	var out []string
	skipped := false
	for k, op := range ops {
		if !keep[k] {
			skipped = true
			continue
		}
		if skipped {
			out = append(out, "…")
			skipped = false
		}
		out = append(out, op)
	}
	return strings.Join(out, "\n")
}
