// Package importer migrates a folder of markdown notes (with the legacy
// "**Last updated:** / **Tags:**" header) into the memory store.
package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Boodya/mcp-agent-memory/internal/chunker"
	"github.com/Boodya/mcp-agent-memory/internal/secrets"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// partLimit is the target body size of one imported note; the store allows 20 KB,
// the rest is headroom for the "further parts" footer.
const partLimit = 17000

// Override changes how one source file is imported.
type Override struct {
	Path    string   `json:"path,omitempty"`
	Type    string   `json:"type,omitempty"`
	Summary string   `json:"summary,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}

// Config tunes the import. Keys are source paths relative to the root, with '/'.
type Config struct {
	Skip  []string            `json:"skip,omitempty"`
	Notes map[string]Override `json:"notes,omitempty"`
}

// LoadConfig reads a JSON config file.
func LoadConfig(file string) (Config, error) {
	var c Config
	b, err := os.ReadFile(file)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", file, err)
	}
	return c, nil
}

// Item is one note to create.
type Item struct {
	Source string
	store.PutParams
}

// Plan is the result of analysing a folder.
type Plan struct {
	Items    []Item
	Skipped  []string
	Redacted []string
	Split    []string
	Warnings []string
}

type source struct {
	rel     string
	body    string
	title   string
	tags    []string
	at      time.Time
	newPath string
	typ     string
	ov      Override
}

var (
	lastUpdatedRe = regexp.MustCompile(`^\*\*Last updated:\*\*\s*(.*?)\s*$`)
	tagsRe        = regexp.MustCompile(`^\*\*Tags:\*\*\s*(.*?)\s*$`)
	dateRe        = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	tagSplitRe    = regexp.MustCompile(`[,;\s]+`)
	mdLinkRe      = regexp.MustCompile(`\]\(<?([^)<>#]+\.md)((?:#[^)<>]*)?)>?\)`)
	pathRefRe     = regexp.MustCompile("(^|[^\\w/.\\-])((?:\\.\\./|\\./)*(?:topics|people|resources|knowledge|decisions|memory)/[\\w.\\-/]+\\.md)")
	linkSyntaxRe  = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
)

// Build analyses root and returns the notes to create.
func Build(root string, cfg Config) (*Plan, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	plan := &Plan{}
	skip := map[string]bool{}
	for _, s := range cfg.Skip {
		skip[strings.ToLower(s)] = true
	}
	var srcs []*source
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		switch {
		case strings.Contains(strings.ToLower(filepath.Base(rel)), ".db"):
			return nil // the database itself and its WAL/SHM files
		case !strings.EqualFold(filepath.Ext(rel), ".md"):
			plan.Skipped = append(plan.Skipped, rel+": not markdown")
		case skip[strings.ToLower(rel)]:
			plan.Skipped = append(plan.Skipped, rel+": skipped by config")
		default:
			s, err := readSource(p, rel)
			if err != nil {
				plan.Warnings = append(plan.Warnings, rel+": "+err.Error())
				return nil
			}
			s.ov = cfg.Notes[rel]
			srcs = append(srcs, s)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(srcs, func(i, j int) bool { return srcs[i].rel < srcs[j].rel })

	used := map[string]string{}
	pathOf := map[string]string{} // lower-case source path -> new path
	for _, s := range srcs {
		np, typ, err := target(s)
		if err != nil {
			plan.Warnings = append(plan.Warnings, s.rel+": "+err.Error())
			continue
		}
		if other, dup := used[np]; dup {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: path %s already taken by %s, renamed", s.rel, np, other))
			np = strings.TrimSuffix(np, ".md") + "-2.md"
		}
		used[np] = s.rel
		s.newPath, s.typ = np, typ
		pathOf[strings.ToLower(s.rel)] = np
	}

	for _, s := range srcs {
		if s.newPath == "" {
			continue
		}
		body := rewriteLinks(s.body, s.rel, pathOf)
		summary := s.ov.Summary
		if summary == "" {
			summary = deriveSummary(body, s.title)
		}
		tags := s.tags
		if s.ov.Tags != nil {
			tags = s.ov.Tags
		}
		if b, names := secrets.Redact(body); len(names) > 0 {
			body = b
			plan.Redacted = append(plan.Redacted, fmt.Sprintf("%s: %s", s.rel, strings.Join(names, ", ")))
		}
		summary, _ = secrets.Redact(summary)
		aliases := s.ov.Aliases
		if aliases == nil && s.typ == "person" {
			aliases = personAliases(s)
		}
		base := store.PutParams{Path: s.newPath, Summary: oneLine(summary), Type: s.typ, Tags: capTags(tags), Aliases: aliases, At: s.at}

		if len(body) <= store.MaxBodyBytes {
			it := Item{Source: s.rel, PutParams: base}
			it.Body = body
			plan.Items = append(plan.Items, it)
			continue
		}
		parts := splitBody(body, partLimit)
		plan.Split = append(plan.Split, fmt.Sprintf("%s -> %d notes (%d KB)", s.rel, len(parts), len(body)/1024))
		for _, it := range buildParts(s, base, parts) {
			if len(it.Body) > store.MaxBodyBytes {
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: part %s is still %d bytes", s.rel, it.Path, len(it.Body)))
			}
			plan.Items = append(plan.Items, it)
		}
	}
	return plan, nil
}

func readSource(p, rel string) (*source, error) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	text := strings.TrimPrefix(string(raw), "\ufeff")
	if !utf8.ValidString(text) {
		return nil, errors.New("not valid UTF-8")
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.ReplaceAll(text, "\ufffd\\u000d\ufffd", "") // garbled emoji in a legacy heading
	s := &source{rel: rel, at: fi.ModTime()}

	var kept []string
	for i, l := range strings.Split(text, "\n") {
		if i < 25 {
			if m := lastUpdatedRe.FindStringSubmatch(l); m != nil {
				if d := dateRe.FindString(m[1]); d != "" {
					if t, err := time.ParseInLocation("2006-01-02", d, time.Local); err == nil && t.Before(time.Now()) {
						s.at = t.Add(12 * time.Hour)
					}
				}
				continue
			}
			if m := tagsRe.FindStringSubmatch(l); m != nil {
				s.tags = parseTags(m[1])
				continue
			}
		}
		kept = append(kept, l)
	}
	body := strings.TrimSpace(strings.Join(kept, "\n"))
	if body == "" {
		return nil, errors.New("empty note")
	}
	for _, sec := range chunker.Sections(body) {
		if sec.Level == 1 {
			s.title = sec.Title
			break
		}
	}
	if s.title == "" {
		base := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
		s.title = strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(base))
		body = "# " + s.title + "\n\n" + body
	}
	s.body = body + "\n"
	return s, nil
}

// personAliases lets a person be found by the file name as well as by the full name in the title.
func personAliases(s *source) []string {
	file := strings.TrimSuffix(path.Base(s.rel), ".md")
	short := strings.Join(strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(file)), " ")
	var out []string
	if t := strings.TrimSpace(s.title); t != "" {
		out = append(out, t)
	}
	if short != "" && !strings.EqualFold(short, s.title) {
		words := strings.Fields(short)
		for i, w := range words {
			r := []rune(w)
			words[i] = strings.ToUpper(string(r[:1])) + string(r[1:])
		}
		out = append(out, strings.Join(words, " "))
	}
	return out
}

func parseTags(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range tagSplitRe.Split(s, -1) {
		t = strings.ToLower(strings.TrimLeft(strings.TrimSpace(t), "#"))
		if t == "" || utf8.RuneCountInString(t) > 40 || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func capTags(tags []string) []string {
	if len(tags) > 10 {
		tags = tags[:10]
	}
	return tags
}

var dirMap = map[string]string{
	"people": "/people", "topics": "/topics", "decisions": "/decisions", "knowledge": "/knowledge",
	"resources": "/resources", "memory": "/snapshots",
}

// target decides the new path and type of a source note.
func target(s *source) (string, string, error) {
	dir, name := "", s.rel
	if i := strings.Index(s.rel, "/"); i >= 0 {
		dir, name = s.rel[:i], s.rel[i+1:]
	}
	typ := "topic"
	var np string
	switch dir {
	case "":
		np = "/topics/" + name
		if strings.EqualFold(name, "inbox.md") {
			np = "/inbox.md"
		}
	case "people":
		np, typ = "/people/"+name, "person"
	case "topics":
		np = "/topics/" + name
		for _, t := range s.tags {
			if t == "project" {
				np, typ = "/projects/"+name, "project"
				break
			}
		}
	default:
		prefix, ok := dirMap[dir]
		if !ok {
			prefix = "/" + dir
		}
		np = prefix + "/" + name
	}
	if s.ov.Path != "" {
		np = s.ov.Path
	}
	if s.ov.Type != "" {
		typ = s.ov.Type
	}
	np, err := store.NormalizePath(np)
	return np, typ, err
}

func rewriteLinks(body, rel string, pathOf map[string]string) string {
	dir := path.Dir(rel)
	body = mdLinkRe.ReplaceAllStringFunc(body, func(m string) string {
		sub := mdLinkRe.FindStringSubmatch(m)
		href := sub[1]
		if strings.Contains(href, "://") || strings.HasPrefix(href, "/") {
			return m
		}
		for _, cand := range []string{path.Join(dir, href), href} {
			if np, ok := pathOf[strings.ToLower(path.Clean(cand))]; ok {
				return "](" + np + sub[2] + ")"
			}
		}
		return m
	})
	return pathRefRe.ReplaceAllStringFunc(body, func(m string) string {
		sub := pathRefRe.FindStringSubmatch(m)
		ref := sub[2]
		for strings.HasPrefix(ref, "../") || strings.HasPrefix(ref, "./") {
			ref = strings.TrimPrefix(strings.TrimPrefix(ref, "../"), "./")
		}
		if np, ok := pathOf[strings.ToLower(ref)]; ok {
			return sub[1] + np
		}
		return m
	})
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func cleanInline(s string) string {
	s = linkSyntaxRe.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("**", "", "__", "", "`", "").Replace(s)
	return strings.Trim(oneLine(s), " -*#>|")
}

func deriveSummary(body, title string) string {
	for _, sec := range chunker.Sections(body) {
		if sec.Level == 2 && strings.EqualFold(sec.Title, "summary") {
			if p := firstParagraph(body[sec.Body:sec.End]); p != "" {
				return limitSummary(p)
			}
		}
	}
	if s := tableSummary(body, title); s != "" {
		return limitSummary(s)
	}
	if p := firstParagraph(body); p != "" {
		return limitSummary(p)
	}
	return limitSummary(title)
}

var metaLineRe = regexp.MustCompile(`(?i)^\*{0,2}(date|дата|version|версия|source|источник|format|related|purpose|report date|prepared by|document|документ|owner|position|позиция|tasks excluded|role|status|target audience|last updated|platform)\b[^:\n]{0,25}:`)

// firstParagraph returns the first run of plain text lines, skipping headings, tables,
// rules and "Key: value" header lines.
func firstParagraph(text string) string {
	var para []string
	inFence := false
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			inFence = !inFence
			continue
		}
		skip := inFence || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "|") || strings.HasPrefix(t, "---") ||
			strings.HasPrefix(t, "===") || strings.HasPrefix(t, "> [!") || (len(para) == 0 && metaLineRe.MatchString(t))
		if t == "" || skip {
			if len(para) > 0 {
				break
			}
			continue
		}
		if c := cleanInline(t); c != "" {
			para = append(para, c)
		}
	}
	return oneLine(strings.Join(para, " "))
}

var tableRowRe = regexp.MustCompile(`^\|\s*\*\*([^*|]+)\*\*\s*\|\s*([^|]*?)\s*\|`)

// tableSummary builds "Name — Title, Stream; Specialization" from the "| **Title** | ... |" role table of a person note.
func tableSummary(body, title string) string {
	vals := map[string]string{}
	for _, l := range strings.Split(body, "\n") {
		if m := tableRowRe.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			vals[strings.ToLower(strings.TrimSpace(m[1]))] = cleanInline(m[2])
		}
	}
	role := vals["title"]
	if role == "" {
		role = vals["role"]
	}
	if role == "" {
		return ""
	}
	out := title + " — " + role
	if v := vals["stream"]; v != "" {
		out += ", " + v
	}
	for _, k := range []string{"специализация", "specialization", "company", "компания"} {
		if v := vals[k]; v != "" {
			out += "; " + v
			break
		}
	}
	return out
}

func limitSummary(s string) string {
	const maxLen = store.MaxSummaryLen
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	head := string([]rune(s)[:maxLen])
	best := -1
	for _, sep := range []string{". ", "! ", "? ", "; "} {
		if i := strings.LastIndex(head, sep); i > best {
			best = i
		}
	}
	if best >= 50 {
		return strings.TrimSpace(head[:best+1])
	}
	head = string([]rune(s)[:maxLen-1])
	if i := strings.LastIndex(head, " "); i > 0 && utf8.RuneCountInString(head[:i]) > maxLen/2 {
		head = head[:i]
	}
	return strings.TrimRight(head, " ,;:-") + "…"
}

// splitBody cuts body into parts of at most limit bytes along heading boundaries.
func splitBody(body string, limit int) []string {
	var parts []string
	cur := ""
	for _, p := range units(body, 2, limit) {
		if cur != "" && len(cur)+len(p) > limit {
			parts = append(parts, cur)
			cur = ""
		}
		cur += p
	}
	if strings.TrimSpace(cur) != "" {
		parts = append(parts, cur)
	}
	return parts
}

// units splits text at headings of the given level (then deeper levels, then paragraphs,
// lines and finally runes) until every unit fits into limit.
func units(text string, level, limit int) []string {
	if len(text) <= limit {
		return []string{text}
	}
	if level > 6 {
		return splitText(text, limit)
	}
	var cuts []int
	for _, s := range chunker.Sections(text) {
		if s.Level == level && s.Start > 0 {
			cuts = append(cuts, s.Start)
		}
	}
	if len(cuts) == 0 {
		return units(text, level+1, limit)
	}
	var out []string
	prev := 0
	for _, c := range append(cuts, len(text)) {
		out = append(out, units(text[prev:c], level+1, limit)...)
		prev = c
	}
	return out
}

// splitText splits on blank lines, then lines, then runes.
func splitText(text string, limit int) []string {
	var out []string
	for _, sep := range []string{"\n\n", "\n"} {
		pieces := strings.SplitAfter(text, sep)
		if len(pieces) < 2 || pieces[1] == "" && len(pieces) == 2 {
			continue
		}
		cur := ""
		for _, p := range pieces {
			if len(p) > limit {
				if cur != "" {
					out = append(out, cur)
					cur = ""
				}
				out = append(out, splitText(p, limit)...)
				continue
			}
			if cur != "" && len(cur)+len(p) > limit {
				out = append(out, cur)
				cur = ""
			}
			cur += p
		}
		if cur != "" {
			out = append(out, cur)
		}
		return out
	}
	for len(text) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		out = append(out, text[:cut])
		text = text[cut:]
	}
	if text != "" {
		out = append(out, text)
	}
	return out
}

func headings(part string, n int) []string {
	var out []string
	for _, s := range chunker.Sections(part) {
		if s.Level >= 2 && len(out) < n {
			out = append(out, s.Title)
		}
	}
	return out
}

func slugOf(hs []string) string {
	if len(hs) == 0 {
		return "part"
	}
	r := []rune(chunker.Slug(hs[0]))
	if len(r) > 40 {
		r = r[:40]
	}
	if s := strings.Trim(string(r), "-"); s != "" {
		return s
	}
	return "part"
}

// buildParts turns the pieces into notes: the first keeps the original path and gets a
// list of the others; the rest live under <path>/NN-<heading>.md and link back.
func buildParts(s *source, base store.PutParams, parts []string) []Item {
	basePath := strings.TrimSuffix(s.newPath, ".md")
	n := len(parts)
	paths := make([]string, n)
	labels := make([]string, n)
	paths[0] = s.newPath
	for i := range parts {
		if i > 0 {
			paths[i] = fmt.Sprintf("%s/%02d-%s.md", basePath, i+1, slugOf(headings(parts[i], 1)))
		}
		labels[i] = fmt.Sprintf("part %d", i+1)
		if hs := headings(parts[i], 3); len(hs) > 0 {
			labels[i] += ": " + strings.Join(hs, ", ")
		}
	}
	var items []Item
	for i, p := range parts {
		it := Item{Source: s.rel, PutParams: base}
		it.Path = paths[i]
		var sb strings.Builder
		if i == 0 {
			sb.WriteString(strings.TrimRight(p, "\n"))
			sb.WriteString("\n\n## Further parts\n\nThis note is split because of its size. Continues in:\n")
			for j := 1; j < n; j++ {
				fmt.Fprintf(&sb, "- [%s](%s)\n", labels[j], paths[j])
			}
		} else {
			fmt.Fprintf(&sb, "# %s — part %d/%d\n\n", s.title, i+1, n)
			sb.WriteString(strings.TrimRight(p, "\n"))
			fmt.Fprintf(&sb, "\n\n---\nPart %d of %d of [%s](%s).\n", i+1, n, s.title, s.newPath)
			it.Summary = limitSummary(s.title + " — " + labels[i])
		}
		it.Body = sb.String()
		items = append(items, it)
	}
	return items
}

// Result counts what Apply did.
type Result struct {
	Created, Updated, Unchanged, Existing int
	Errors                                []string
}

// Apply writes the plan to the store. Existing notes are left alone unless overwrite is set.
func Apply(ctx context.Context, st *store.Store, plan *Plan, overwrite bool) Result {
	var res Result
	for _, it := range plan.Items {
		cur, err := st.Get(ctx, it.Path)
		switch {
		case err == nil && !overwrite:
			res.Existing++
		case err == nil:
			if cur.Body == it.Body && cur.Summary == it.Summary {
				res.Unchanged++
				continue
			}
			p := it.PutParams
			p.IfVersion = cur.Version
			if _, _, err := st.Put(ctx, p); err != nil {
				res.Errors = append(res.Errors, it.Path+": "+err.Error())
				continue
			}
			res.Updated++
		case errors.Is(err, store.ErrNotFound):
			if _, _, err := st.Put(ctx, it.PutParams); err != nil {
				res.Errors = append(res.Errors, it.Path+" ("+it.Source+"): "+err.Error())
				continue
			}
			res.Created++
		default:
			res.Errors = append(res.Errors, it.Path+": "+err.Error())
		}
	}
	return res
}
