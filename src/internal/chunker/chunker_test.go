package chunker

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestShortNoteIsOneChunk(t *testing.T) {
	c := Split("# T\n- a\n- b")
	if len(c) != 1 || c[0].Anchor != "" {
		t.Fatalf("%+v", c)
	}
}

func TestSplitByHeadings(t *testing.T) {
	long := strings.Repeat("слово ", 60)
	body := "intro\n\n# Top\n" + long + "\n## Storage\n" + long + "\n## API\nshort\n"
	chunks := Split(body)
	var paths []string
	for _, c := range chunks {
		if utf8.RuneCountInString(c.Text) > MaxChunk {
			t.Fatalf("chunk too big: %d", utf8.RuneCountInString(c.Text))
		}
		paths = append(paths, c.HeadingPath)
	}
	joined := strings.Join(paths, "|")
	if !strings.Contains(joined, "Top > Storage") || !strings.Contains(joined, "Top > API") {
		t.Fatalf("paths: %v", paths)
	}
}

func TestSectionsIgnoreFences(t *testing.T) {
	body := "# A\n```\n# not heading\n```\n## B\nx\n# C\n"
	secs := Sections(body)
	if len(secs) != 3 {
		t.Fatalf("%+v", secs)
	}
	if body[secs[0].Start:secs[0].End] != "# A\n```\n# not heading\n```\n## B\nx\n" {
		t.Fatalf("subtree: %q", body[secs[0].Start:secs[0].End])
	}
	if s, ok := FindSection(secs, "a > b"); !ok || s.Title != "B" {
		t.Fatalf("find: %+v %v", s, ok)
	}
}

func TestHugeParagraphSplit(t *testing.T) {
	body := "# H\n" + strings.Repeat("x", 2000)
	for _, c := range Split(body) {
		if utf8.RuneCountInString(c.Text) > MaxChunk {
			t.Fatal("too big")
		}
	}
}

func TestHeadingKeepsTrailingHash(t *testing.T) {
	secs := Sections("# T\n\n## C#\n\n## F# ##\n")
	if len(secs) != 3 || secs[1].Title != "C#" || secs[2].Title != "F#" {
		t.Fatalf("%+v", secs)
	}
}
