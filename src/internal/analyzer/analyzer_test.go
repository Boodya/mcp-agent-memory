package analyzer

import (
	"reflect"
	"testing"
)

func TestRussianMorphology(t *testing.T) {
	a := Terms("функции")
	b := Terms("функцию")
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("stems differ: %v vs %v", a, b)
	}
	if !reflect.DeepEqual(Terms("Ёлка"), Terms("елка")) {
		t.Fatal("ё/е not folded")
	}
}

func TestEnglishAndMixed(t *testing.T) {
	if !reflect.DeepEqual(Terms("functions"), Terms("function")) {
		t.Fatal("english stemming failed")
	}
	got := Terms("azure функции")
	if len(got) != 2 || got[0] != "azur" {
		t.Fatalf("mixed: %v", got)
	}
}

func TestStopWordsDroppedFromQuery(t *testing.T) {
	got := Terms("что я писал про azure")
	if len(got) != 1 || got[0] != "azur" {
		t.Fatalf("got %v", got)
	}
	if len(Terms("the")) != 1 {
		t.Fatal("query of only stop words must not be empty")
	}
}

func TestCompounds(t *testing.T) {
	toks := Tokenize("see snake_case and v1.5 in file.txt")
	var norms []string
	for _, tk := range toks {
		norms = append(norms, tk.Norm)
	}
	want := []string{"see", "snake_case", "snake", "case", "and", "v1.5", "v1", "in", "file.txt", "file", "txt"}
	if !reflect.DeepEqual(norms, want) {
		t.Fatalf("got %v", norms)
	}
}

func TestOffsets(t *testing.T) {
	text := "Привет, мир"
	toks := Tokenize(text)
	if text[toks[1].Start:toks[1].End] != "мир" {
		t.Fatalf("bad offsets: %+v", toks)
	}
}

func TestDiacritics(t *testing.T) {
	if Normalize("Café") != "cafe" {
		t.Fatal(Normalize("Café"))
	}
	if Normalize("Йога") != "йога" {
		t.Fatal(Normalize("Йога"))
	}
}
