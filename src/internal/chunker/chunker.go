// Package chunker splits markdown notes into sections and search chunks.
package chunker

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxChunk is the target maximum chunk size in characters.
const MaxChunk = 600

// Section is a markdown heading with the byte range of its whole subtree.
type Section struct {
	Level int
	Title string
	Slug  string
	Start int // byte offset of the heading line
	Body  int // byte offset right after the heading line
	End   int // end of the section, including subsections
}

// Chunk is one searchable piece of a note.
type Chunk struct {
	Ord         int
	HeadingPath string // "A > B"
	Anchor      string // slug of the deepest heading, "" before the first heading
	Text        string
}

// Slug lower-cases s and replaces runs of non-alphanumerics with '-'.
func Slug(s string) string {
	var sb strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(r)
			dash = false
		} else if !dash && sb.Len() > 0 {
			sb.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(sb.String(), "-")
}

// Sections lists headings of body (fenced code blocks are ignored).
func Sections(body string) []Section {
	var secs []Section
	inFence := false
	pos := 0
	for pos <= len(body) {
		nl := strings.IndexByte(body[pos:], '\n')
		lineEnd := len(body)
		next := len(body) + 1
		if nl >= 0 {
			lineEnd = pos + nl
			next = lineEnd + 1
		}
		line := strings.TrimRight(body[pos:lineEnd], "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
		} else if !inFence {
			if lvl, title := parseHeading(line); lvl > 0 {
				bodyStart := lineEnd
				if nl >= 0 {
					bodyStart = next
				}
				secs = append(secs, Section{Level: lvl, Title: title, Slug: Slug(title), Start: pos, Body: bodyStart})
			}
		}
		pos = next
	}
	for i := range secs {
		secs[i].End = len(body)
		for j := i + 1; j < len(secs); j++ {
			if secs[j].Level <= secs[i].Level {
				secs[i].End = secs[j].Start
				break
			}
		}
	}
	return secs
}

func parseHeading(line string) (int, string) {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n >= len(line) || (line[n] != ' ' && line[n] != '\t') {
		return 0, ""
	}
	title := strings.TrimSpace(line[n:])
	// An optional closing "##" sequence must be separated by a space: "## C#" keeps its '#'.
	if t := strings.TrimRight(title, "#"); t != title && (t == "" || strings.HasSuffix(t, " ") || strings.HasSuffix(t, "\t")) {
		title = strings.TrimSpace(t)
	}
	if title == "" {
		return 0, ""
	}
	return n, title
}

// FindSection finds a section by slug, title or "A > B" heading path.
func FindSection(secs []Section, name string) (Section, bool) {
	want := Slug(strings.ReplaceAll(name, ">", " "))
	wantLast := Slug(name[strings.LastIndex(name, ">")+1:])
	for _, s := range secs {
		if s.Slug == want || strings.EqualFold(s.Title, strings.TrimSpace(name)) {
			return s, true
		}
	}
	for _, s := range secs {
		if s.Slug == wantLast {
			return s, true
		}
	}
	return Section{}, false
}

// Split cuts body into chunks. A short note is a single chunk.
func Split(body string) []Chunk {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	if utf8.RuneCountInString(body) <= MaxChunk {
		return []Chunk{{Ord: 0, Text: strings.TrimSpace(body)}}
	}
	secs := Sections(body)
	var chunks []Chunk
	add := func(path, anchor, text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		for _, piece := range pack(text, MaxChunk, []string{"\n\n", "\n", ". ", " "}) {
			if strings.TrimSpace(piece) == "" {
				continue
			}
			chunks = append(chunks, Chunk{Ord: len(chunks), HeadingPath: path, Anchor: anchor, Text: strings.TrimSpace(piece)})
		}
	}
	first := len(body)
	if len(secs) > 0 {
		first = secs[0].Start
	}
	add("", "", body[:first])

	var stack []Section
	for i, s := range secs {
		for len(stack) > 0 && stack[len(stack)-1].Level >= s.Level {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, s)
		end := len(body)
		if i+1 < len(secs) {
			end = secs[i+1].Start
		}
		titles := make([]string, len(stack))
		for k, st := range stack {
			titles[k] = st.Title
		}
		add(strings.Join(titles, " > "), s.Slug, body[s.Body:end])
	}
	return chunks
}

// pack greedily joins pieces into parts of at most max characters, splitting
// oversize pieces on progressively finer separators.
func pack(text string, max int, seps []string) []string {
	if utf8.RuneCountInString(text) <= max {
		return []string{text}
	}
	if len(seps) == 0 {
		r := []rune(text)
		var out []string
		for len(r) > 0 {
			n := max
			if n > len(r) {
				n = len(r)
			}
			out = append(out, string(r[:n]))
			r = r[n:]
		}
		return out
	}
	sep := seps[0]
	raw := strings.SplitAfter(text, sep)
	var out []string
	cur := ""
	flush := func() {
		if cur != "" {
			out = append(out, cur)
			cur = ""
		}
	}
	for _, p := range raw {
		if p == "" {
			continue
		}
		if utf8.RuneCountInString(p) > max {
			flush()
			out = append(out, pack(p, max, seps[1:])...)
			continue
		}
		if utf8.RuneCountInString(cur)+utf8.RuneCountInString(p) > max {
			flush()
		}
		cur += p
	}
	flush()
	return out
}
