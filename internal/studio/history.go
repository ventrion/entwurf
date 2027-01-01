package studio

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Match struct {
	Index int    `json:"message"`
	Role  string `json:"role"`
	View  string `json:"view,omitempty"`
	Text  string `json:"excerpt"`
}

// Search walks the whole project transcript. Indexes are one-based so an agent
// can use them to fetch individual messages and cite them in the conversation.
func Search(history []Message, query string, offset, limit int) ([]Match, bool) {
	terms := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	type scored struct {
		index, score int
	}
	var ranked []scored
	for i := range history {
		body := strings.ToLower(history[i].Text + "\n" + history[i].View)
		score := 0
		for _, word := range terms {
			if strings.Contains(body, word) {
				score++
			}
		}
		if score > 0 || len(terms) == 0 {
			ranked = append(ranked, scored{i, score})
		}
	}
	slices.SortFunc(ranked, func(a, b scored) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return b.index - a.index
	})
	start := min(len(ranked), max(0, offset))
	end := start + min(len(ranked)-start, max(0, limit))
	matches := make([]Match, 0, end-start)
	for _, hit := range ranked[start:end] {
		m := history[hit.index]
		excerpt := m.Text
		for _, term := range terms {
			// Iterate over original byte positions since lowercase Unicode can
			// change the length of the string.
			if pos := indexFold(excerpt, term); pos >= 0 {
				start := max(0, pos-75)
				for start < pos && !utf8.RuneStart(excerpt[start]) {
					start++
				}
				excerpt = excerpt[start:]
				if start > 0 {
					excerpt = "…" + excerpt
				}
				break
			}
		}
		matches = append(matches, Match{hit.index + 1, m.Role, m.View, Clip(excerpt, 300)})
	}
	return matches, end < len(ranked)
}

func indexFold(text, lower string) int {
	for i := range text {
		end := i
		for range lower {
			if end == len(text) {
				return -1
			}
			_, size := utf8.DecodeRuneInString(text[end:])
			end += size
		}
		if strings.EqualFold(text[i:end], lower) {
			return i
		}
	}
	return -1
}

func Clip(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes - len("…")
	if n <= 0 {
		return ""
	}
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
