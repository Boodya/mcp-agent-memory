package memory

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Boodya/mcp-agent-memory/internal/chunker"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// Limits of the brief, in characters.
const (
	DefaultBrief = 8000
	MaxBrief     = 20000
)

const dueSoonDays = 14

var datedRe = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)

func clip(text, path string, n int) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	cut := string([]rune(text)[:n])
	if i := strings.LastIndexByte(cut, '\n'); i > len(cut)*2/3 {
		cut = cut[:i]
	}
	return cut + "\n[cut: memory_read " + path + "]"
}

// belongs reports whether the note is part of the project named by slug.
func belongs(n *store.Note, slug string) bool {
	p := strings.TrimSuffix(n.Path, ".md")
	for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if chunker.Slug(seg) == slug {
			return true
		}
	}
	if base := p[strings.LastIndex(p, "/")+1:]; strings.HasPrefix(p, "/projects/") && strings.HasPrefix(chunker.Slug(base), slug+"-") {
		return true
	}
	return slices.ContainsFunc(n.Tags, func(t string) bool { return chunker.Slug(t) == slug }) ||
		slices.ContainsFunc(n.Aliases, func(a string) bool { return chunker.Slug(a) == slug })
}

// mainNote picks the overview of a project: a note named as one, else the most
// recently updated note that is not a journal.
func mainNote(notes []*store.Note, slug string) *store.Note {
	p := "/projects/" + slug
	for _, want := range []string{p + "/overview.md", p + ".md", p + "-overview.md", p + "-path.md"} {
		for _, n := range notes {
			if n.Path == want {
				return n
			}
		}
	}
	for _, n := range notes {
		if strings.HasSuffix(n.Path, "/overview.md") {
			return n
		}
	}
	var best *store.Note
	for _, n := range notes {
		if !Outdated(n) && !journal(n) && (best == nil || n.UpdatedAt.After(best.UpdatedAt)) {
			best = n
		}
	}
	if best == nil {
		return notes[0]
	}
	return best
}

func journal(n *store.Note) bool {
	// A journal has at least one level-2 heading with a date in it.
	return slices.ContainsFunc(chunker.Sections(n.Body), func(s chunker.Section) bool {
		return s.Level == 2 && datedRe.MatchString(s.Title)
	})
}

// Brief gathers what a session needs to start working: preferences, the project
// overview, reminders, open items and the latest dated entries.
func Brief(ctx context.Context, st *store.Store, project string, maxChars int, now time.Time) (string, error) {
	if maxChars <= 0 {
		maxChars = DefaultBrief
	}
	maxChars = min(max(maxChars, 1000), MaxBrief)
	all, err := st.All(ctx)
	if err != nil {
		return "", err
	}
	var profile, inbox *store.Note
	for _, n := range all {
		switch n.Path {
		case "/profile.md":
			profile = n
		case InboxPath:
			inbox = n
		}
	}
	slug := chunker.Slug(project)
	var own []*store.Note
	if slug != "" {
		for _, n := range all {
			if belongs(n, slug) {
				own = append(own, n)
			}
		}
		if len(own) == 0 {
			return "", store.UserError("no notes for project " + project + ". Known: " + strings.Join(projects(all), ", "))
		}
	}

	var sb strings.Builder
	room := func() int { return maxChars - utf8.RuneCountInString(sb.String()) }
	if profile != nil {
		fmt.Fprintf(&sb, "## Profile\n%s\n", clip(profile.Body, profile.Path, maxChars/8))
	}
	var main *store.Note
	if slug != "" {
		main = mainNote(own, slug)
		flag := ""
		if Outdated(main) {
			flag = " OUTDATED"
		}
		fmt.Fprintf(&sb, "\n## Overview: %s v%d%s\n%s\n", main.Path, main.Version, flag, clip(main.Body, main.Path, maxChars/4))
	}

	scope := own
	if slug == "" {
		scope = all
	}
	soon := now.AddDate(0, 0, dueSoonDays).Format(time.DateOnly)
	today := now.Format(time.DateOnly)
	var due []string
	for _, r := range Due(scope) {
		if r.Date <= soon && len(due) < 15 {
			late := ""
			if r.Date < today {
				late = " OVERDUE"
			}
			due = append(due, fmt.Sprintf("- %s%s %s (%s)", r.Date, late, r.Text, r.Path))
		}
	}
	if len(due) > 0 {
		fmt.Fprintf(&sb, "\n## Due (today %s)\n%s\n", today, strings.Join(due, "\n"))
	}
	if inbox != nil {
		if k := strings.Count(inbox.Body, "- [ ] "); k > 0 {
			fmt.Fprintf(&sb, "\n## Inbox\n%d captured items wait to be sorted: memory_read %s\n", k, InboxPath)
		}
	}

	if slug != "" {
		var open []string
		for _, n := range own {
			if Outdated(n) {
				continue
			}
			lines(n.Body, func(l string) {
				if t := strings.TrimSpace(l); strings.HasPrefix(t, "- [ ] ") {
					open = append(open, truncate(t, 160)+" ("+n.Path+")")
				}
			})
		}
		if len(open) > 0 {
			shown := 0
			var block strings.Builder
			for _, o := range open {
				if shown == 25 || utf8.RuneCountInString(block.String()) > maxChars/8 {
					break
				}
				block.WriteString(o + "\n")
				shown++
			}
			fmt.Fprintf(&sb, "\n## Open items (%d of %d)\n%s", shown, len(open), block.String())
		}
	}

	// The list of notes is kept short, so that the latest entries get the rest.
	list := own
	title := "Notes of the project"
	if slug == "" {
		list = slices.Clone(all)
		sort.SliceStable(list, func(i, j int) bool { return list[i].UpdatedAt.After(list[j].UpdatedAt) })
		list = list[:min(10, len(list))]
		title = "Recently updated"
	}
	var index strings.Builder
	for i, n := range list {
		if i == 30 || utf8.RuneCountInString(index.String()) > maxChars/5 {
			fmt.Fprintf(&index, "- … %d more\n", len(list)-i)
			break
		}
		flag := ""
		if Outdated(n) {
			flag = " OUTDATED"
		}
		fmt.Fprintf(&index, "- %s%s: %s\n", n.Path, flag, truncate(n.Summary, 70))
	}

	if slug != "" {
		type entry struct {
			date, ref, text string
			part, pos       int
		}
		var entries []entry
		for _, n := range own {
			if Outdated(n) || n == main {
				continue
			}
			part := 1
			if m := partRe.FindStringSubmatch(n.Path); m != nil {
				fmt.Sscan(m[2], &part)
			}
			if !journal(n) {
				continue
			}
			// A section without a date of its own follows the one before it, or
			// the day the note was started.
			date := n.CreatedAt.Format(time.DateOnly)
			if head := datedRe.FindString(n.Summary); head != "" {
				date = head
			}
			for i, s := range chunker.Sections(n.Body) {
				if s.Level != 2 {
					continue
				}
				if d := datedRe.FindString(s.Title); d != "" {
					date = d
				}
				entries = append(entries, entry{date, n.Path + "#" + s.Slug, n.Body[s.Start:s.End], part, i})
			}
		}
		sort.SliceStable(entries, func(i, j int) bool {
			a, b := entries[i], entries[j]
			if a.date != b.date {
				return a.date > b.date
			}
			if a.part != b.part {
				return a.part > b.part
			}
			return a.pos > b.pos
		})
		left := room() - utf8.RuneCountInString(index.String()) - 100
		var block strings.Builder
		for _, e := range entries {
			room := 1200
			if block.Len() == 0 {
				room = max(min(room, left-len(e.ref)*2-40), 200) // the newest entry always gets in
			}
			piece := "### " + e.ref + "\n" + clip(strings.TrimLeft(e.text[strings.IndexByte(e.text+"\n", '\n'):], "\n"), e.ref, room) + "\n"
			if block.Len() > 0 && utf8.RuneCountInString(block.String()+piece) > left {
				break
			}
			block.WriteString(piece)
		}
		if block.Len() > 0 {
			sb.WriteString("\n## Latest entries\n" + block.String())
		}
	}
	fmt.Fprintf(&sb, "\n## %s\n%s", title, index.String())
	return strings.TrimSpace(sb.String()), nil
}

// projects names the known projects, to help after a miss.
func projects(all []*store.Note) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range all {
		rest, ok := strings.CutPrefix(n.Path, "/projects/")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimSuffix(rest, ".md"), "/")
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}
