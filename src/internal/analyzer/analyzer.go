// Package analyzer turns text into normalized, stemmed tokens. The same
// pipeline is used for indexing and for queries.
package analyzer

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/kljensen/snowball"
	"golang.org/x/text/unicode/norm"
)

// Token is one analyzed word with its position in the source text.
type Token struct {
	Norm  string // lower-cased, normalized form
	Stem  string // stemmed form; equals Norm when no stemmer applies
	Start int    // byte offset in the source text
	End   int
	Stop  bool // stop word (kept in the index, dropped from queries)
	Part  bool // sub-part of a compound such as snake_case or 1.5
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func isJoiner(r rune) bool { return r == '.' || r == '_' }

// Tokenize splits text into tokens. A compound with '.' or '_' between word
// characters is emitted whole and again as its parts.
func Tokenize(text string) []Token {
	var out []Token
	runes := []rune(text)
	offs := make([]int, len(runes)+1)
	b := 0
	for i, r := range runes {
		offs[i] = b
		b += utf8.RuneLen(r)
	}
	offs[len(runes)] = b

	i := 0
	for i < len(runes) {
		if !isWordRune(runes[i]) {
			i++
			continue
		}
		start := i
		var partBounds [][2]int
		partStart := i
		for i < len(runes) {
			r := runes[i]
			if isWordRune(r) {
				i++
				continue
			}
			if isJoiner(r) && i+1 < len(runes) && isWordRune(runes[i+1]) {
				partBounds = append(partBounds, [2]int{partStart, i})
				i++
				partStart = i
				continue
			}
			break
		}
		end := i
		if len(partBounds) > 0 {
			partBounds = append(partBounds, [2]int{partStart, end})
			out = append(out, makeToken(string(runes[start:end]), offs[start], offs[end], false, true))
			for _, p := range partBounds {
				s := string(runes[p[0]:p[1]])
				if utf8.RuneCountInString(s) < 2 || allDigits(s) {
					continue
				}
				out = append(out, makeToken(s, offs[p[0]], offs[p[1]], true, false))
			}
			continue
		}
		out = append(out, makeToken(string(runes[start:end]), offs[start], offs[end], false, false))
	}
	return out
}

func allDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

func makeToken(raw string, start, end int, part, compound bool) Token {
	n := Normalize(raw)
	t := Token{Norm: n, Stem: n, Start: start, End: end, Part: part}
	if compound {
		return t
	}
	t.Stop = stopWords[n]
	t.Stem = Stem(n)
	return t
}

// Normalize applies NFKC, lower-casing, ё→е and strips diacritics from words
// without Cyrillic letters (so Cyrillic й is kept).
func Normalize(s string) string {
	s = strings.ToLower(norm.NFKC.String(s))
	s = strings.ReplaceAll(s, "ё", "е")
	if hasCyrillic(s) {
		return s
	}
	var sb strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		sb.WriteRune(r)
	}
	return norm.NFC.String(sb.String())
}

func hasCyrillic(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Cyrillic, r) {
			return true
		}
	}
	return false
}

// stemCache memoizes Stem: snowball is the hot spot of both indexing and scoring.
var stemCache = struct {
	sync.RWMutex
	m map[string]string
}{m: map[string]string{}}

const stemCacheMax = 100000

// Stem stems a normalized word: Cyrillic words with the Russian stemmer,
// Latin words with the English one. Anything else is returned unchanged.
func Stem(w string) string {
	if utf8.RuneCountInString(w) < 3 {
		return w
	}
	stemCache.RLock()
	s, ok := stemCache.m[w]
	stemCache.RUnlock()
	if ok {
		return s
	}
	s = stem(w)
	stemCache.Lock()
	if len(stemCache.m) >= stemCacheMax {
		clear(stemCache.m)
	}
	stemCache.m[w] = s
	stemCache.Unlock()
	return s
}

func stem(w string) string {
	var cyr, lat bool
	for _, r := range w {
		switch {
		case unicode.Is(unicode.Cyrillic, r):
			cyr = true
		case unicode.Is(unicode.Latin, r):
			lat = true
		default:
			return w
		}
	}
	lang := ""
	switch {
	case cyr && !lat:
		lang = "russian"
	case lat && !cyr:
		lang = "english"
	default:
		return w
	}
	s, err := snowball.Stem(w, lang, false)
	if err != nil || s == "" {
		return w
	}
	return s
}

// IndexText returns the space-joined stems of all tokens, ready for FTS5.
func IndexText(text string) string {
	toks := Tokenize(text)
	parts := make([]string, 0, len(toks))
	for _, t := range toks {
		parts = append(parts, t.Stem)
	}
	return strings.Join(parts, " ")
}

// Terms returns the distinct non-stop stems of text in order of appearance.
// If everything is a stop word, the stop words are kept so a query is never empty.
func Terms(text string) []string {
	var out, all []string
	seenAll, seen := map[string]bool{}, map[string]bool{}
	for _, t := range Tokenize(text) {
		if !seenAll[t.Stem] {
			seenAll[t.Stem] = true
			all = append(all, t.Stem)
		}
		if t.Stop || seen[t.Stem] {
			continue
		}
		seen[t.Stem] = true
		out = append(out, t.Stem)
	}
	if len(out) == 0 {
		return all
	}
	return out
}

var stopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`
		a an and are as at be but by for from has have i if in into is it its me my of on or so that the their then there
		these this to was we were what when where which who why will with you your about did do does how not than
		и в во не что он на я с со как а то все она так его но да ты к у же вы за бы по только ее мне было вот от меня
		еще нет о из ему теперь когда даже ну вдруг ли если уже или ни быть был него до вас нибудь опять уж вам сказал
		ведь там потом себя ничего ей может они тут где есть надо ней для мы тебя их чем была сам чтоб без будто чего
		раз тоже себе под будет ж тогда кто этот того потому этого какой совсем ним здесь этом один почти мой тем чтобы
		нее сейчас были куда зачем всех никогда можно при наконец два об другой хоть после над больше тот через эти нас
		про них какая много разве три эту моя впрочем хорошо свою этой перед иногда лучше чуть том нельзя такой им более
		всегда конечно всю между писал`) {
		m[Normalize(w)] = true
	}
	return m
}()
