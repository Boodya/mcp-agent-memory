package memory

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// OutdatedTag marks a note whose content no longer holds.
const OutdatedTag = "outdated"

// Outdated reports whether the note is marked as outdated.
func Outdated(n *store.Note) bool { return slices.Contains(n.Tags, OutdatedTag) }

var outdatedLine = regexp.MustCompile(`(?m)^> Outdated since \d{4}-\d{2}-\d{2}\..*\n\n?`)

// Mark flags a note as outdated (optionally naming its replacement) or clears the flag.
func Mark(ctx context.Context, st *store.Store, path string, outdated bool, replacedBy string, now time.Time) (*store.Note, error) {
	n, err := st.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	body := outdatedLine.ReplaceAllString(n.Body, "")
	tags := slices.DeleteFunc(slices.Clone(n.Tags), func(t string) bool { return t == OutdatedTag })
	if tags == nil {
		tags = []string{}
	}
	if outdated {
		line := "> Outdated since " + now.Format(time.DateOnly) + "."
		if replacedBy != "" {
			r, err := st.Get(ctx, replacedBy)
			if err != nil {
				return nil, store.UserError("replaced_by: note not found: " + replacedBy)
			}
			line += " See [" + r.Path + "](" + r.Path + ")."
		}
		// after the title, if the note starts with one
		if first, rest, ok := strings.Cut(body, "\n"); ok && strings.HasPrefix(first, "# ") {
			body = first + "\n\n" + line + "\n\n" + strings.TrimLeft(rest, "\n")
		} else {
			body = line + "\n\n" + body
		}
		tags = append(tags, OutdatedTag)
	}
	out, _, err := st.Put(ctx, store.PutParams{Path: n.Path, Body: body, Summary: n.Summary, Tags: tags, IfVersion: n.Version})
	return out, err
}

// Reminder is an open line that carries "due:YYYY-MM-DD".
type Reminder struct {
	Path string `json:"path"`
	Date string `json:"date"`
	Text string `json:"text"`
}

var (
	dueRe  = regexp.MustCompile(`(?i)\bdue:(\d{4}-\d{2}-\d{2})\b`)
	doneRe = regexp.MustCompile(`^\s*[-*] \[[xX]\]`)
	bullet = regexp.MustCompile(`^\s*(?:[-*] (?:\[ \] )?|#+ |> )`)
)

// lines calls f for every line of body outside fenced code.
func lines(body string, f func(string)) {
	fence := false
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
		} else if !fence {
			f(l)
		}
	}
}

// Due lists the reminders of the notes, earliest first.
func Due(notes []*store.Note) []Reminder {
	out := []Reminder{}
	for _, n := range notes {
		if Outdated(n) {
			continue
		}
		lines(n.Body, func(l string) {
			m := dueRe.FindStringSubmatch(l)
			if m == nil || doneRe.MatchString(l) {
				return
			}
			if _, err := time.Parse(time.DateOnly, m[1]); err != nil {
				return
			}
			text := strings.TrimSpace(dueRe.ReplaceAllString(bullet.ReplaceAllString(l, ""), ""))
			out = append(out, Reminder{Path: n.Path, Date: m[1], Text: truncate(text, 200)})
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}
