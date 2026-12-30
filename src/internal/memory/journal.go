// Package memory holds the higher-level operations built on the note store:
// journals, project briefs, reminders, outdated marks and version diffs.
// Everything here is deterministic: no model is called.
package memory

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Boodya/mcp-agent-memory/internal/chunker"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// InboxPath is where quick captures wait to be sorted.
const InboxPath = "/inbox.md"

var partRe = regexp.MustCompile(`^(.*)-([1-9][0-9]?)\.md$`)

var folderTypes = map[string]string{"projects": "project", "areas": "area", "people": "person", "lists": "list", "ideas": "idea"}

// Entry is one journal record.
type Entry struct {
	Path   string // the journal; any part of a split one is accepted
	Text   string
	Source string    // "user" or "agent": who the fact comes from
	Date   string    // YYYY-MM-DD, today by default
	Now    time.Time // defaults to time.Now()
}

// Log appends an entry under today's heading. It needs no version, and when the
// note is full it continues in the next part (-2, -3, ...).
func Log(ctx context.Context, st *store.Store, e Entry) (*store.Note, error) {
	path, err := store.NormalizePath(e.Path)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(e.Text)
	if text == "" {
		return nil, store.UserError("text is empty")
	}
	if e.Now.IsZero() {
		e.Now = time.Now()
	}
	if e.Date == "" {
		e.Date = e.Now.Format(time.DateOnly)
	} else if _, err := time.Parse(time.DateOnly, e.Date); err != nil {
		return nil, store.UserError("date must be YYYY-MM-DD")
	}
	text, err = formatEntry(text, e.Source)
	if err != nil {
		return nil, err
	}
	for range 5 {
		n, err := logOnce(ctx, st, path, e.Date, text)
		var ce *store.ConflictError
		if errors.As(err, &ce) {
			continue // somebody wrote in between: read again
		}
		return n, err
	}
	return nil, store.UserError("the journal is being written to by others, try again")
}

func formatEntry(text, source string) (string, error) {
	mark := ""
	switch source {
	case "":
	case "user":
		mark = " (user)"
	case "agent":
		mark = " (inferred)"
	default:
		return "", store.UserError(`source must be "user" or "agent"`)
	}
	if !strings.HasPrefix(text, "- ") && !strings.HasPrefix(text, "* ") && !strings.HasPrefix(text, "#") {
		text = "- " + strings.ReplaceAll(text, "\n", "\n  ")
	}
	first, rest, more := strings.Cut(text, "\n")
	text = first + mark
	if more {
		text += "\n" + rest
	}
	return text, nil
}

// latestPart finds the newest part of the journal that path belongs to.
func latestPart(ctx context.Context, st *store.Store, path string) (base string, last int, err error) {
	base = path
	if m := partRe.FindStringSubmatch(path); m != nil {
		if _, err := st.Get(ctx, m[1]+".md"); err == nil {
			base = m[1] + ".md"
		}
	}
	stem := strings.TrimSuffix(base, ".md")
	list, err := st.List(ctx, store.Filter{PathPrefix: stem + "-"}, 1000)
	if err != nil {
		return "", 0, err
	}
	last = 1
	for _, i := range list {
		if m := partRe.FindStringSubmatch(i.Path); m != nil && m[1] == stem {
			k, _ := strconv.Atoi(m[2])
			last = max(last, k)
		}
	}
	return base, last, nil
}

func partPath(base string, k int) string {
	if k <= 1 {
		return base
	}
	return fmt.Sprintf("%s-%d.md", strings.TrimSuffix(base, ".md"), k)
}

func addEntry(body, date, text string) string {
	body = strings.TrimRight(body, "\n")
	secs := chunker.Sections(body)
	for i := len(secs) - 1; i >= 0; i-- {
		if secs[i].Level <= 2 {
			if secs[i].Level == 2 && secs[i].Title == date {
				return body + "\n" + text + "\n"
			}
			break
		}
	}
	return body + "\n\n## " + date + "\n" + text + "\n"
}

var partSuffix = regexp.MustCompile(`\s*\(part \d+\)$`)

func logOnce(ctx context.Context, st *store.Store, path, date, text string) (*store.Note, error) {
	base, last, err := latestPart(ctx, st, path)
	if err != nil {
		return nil, err
	}
	cur, err := st.Get(ctx, partPath(base, last))
	if errors.Is(err, store.ErrNotFound) {
		title := strings.NewReplacer("-", " ", "_", " ").Replace(strings.TrimSuffix(base[strings.LastIndex(base, "/")+1:], ".md"))
		folder, _, _ := strings.Cut(strings.TrimPrefix(base, "/"), "/")
		n, _, err := st.Put(ctx, store.PutParams{
			Path: base, Type: folderTypes[folder], Summary: truncate("Journal: "+title, store.MaxSummaryLen),
			Body: addEntry("# "+title, date, text),
		})
		return n, err
	}
	if err != nil {
		return nil, err
	}
	body := addEntry(cur.Body, date, text)
	if len(body) <= store.MaxBodyBytes {
		return st.Mutate(ctx, cur.Path, cur.Version, func(string) (string, error) { return body, nil })
	}
	title := partSuffix.ReplaceAllString(cur.Title, "")
	head := fmt.Sprintf("# %s (part %d)\n\nContinues [%s](%s).", title, last+1, cur.Path, cur.Path)
	n, _, err := st.Put(ctx, store.PutParams{
		Path: partPath(base, last+1), Type: cur.Type, Tags: cur.Tags, Body: addEntry(head, date, text),
		Summary: truncate(fmt.Sprintf("Part %d: %s", last+1, partPrefix.ReplaceAllString(cur.Summary, "")), store.MaxSummaryLen),
	})
	return n, err
}

var partPrefix = regexp.MustCompile(`^Part \d+: `)

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
