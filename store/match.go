package store

import (
	"slices"
	"strings"
	"unicode"
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Match is the piece of a description around the searched text.
type Match struct {
	Before string `json:"before"`
	Hit    string `json:"hit"`
	After  string `json:"after"`
}

const matchContext = 50 // characters shown on each side

// findMatch looks for the whole search text, then for its words, longest first
// (a search for "ул. Витоша" should show "Витоша", not some other "ул.").
func findMatch(desc, text string) *Match {
	d := []rune(strings.Join(strings.Fields(desc), " "))
	low := lower(d)
	words := strings.Fields(text)
	slices.SortStableFunc(words, func(a, b string) int { return len(b) - len(a) })
	for _, needle := range append([]string{strings.Join(strings.Fields(text), " ")}, words...) {
		n := lower([]rune(needle))
		if len(n) == 0 {
			continue
		}
		for i := 0; i+len(n) <= len(low); i++ {
			if !slices.Equal(low[i:i+len(n)], n) {
				continue
			}
			end := i + len(n)
			from, to := max(0, i-matchContext), min(len(d), end+matchContext)
			m := &Match{Before: string(d[from:i]), Hit: string(d[i:end]), After: string(d[end:to])}
			if from > 0 {
				m.Before = "…" + m.Before
			}
			if to < len(d) {
				m.After += "…"
			}
			return m
		}
	}
	return nil
}

func lower(r []rune) []rune {
	out := make([]rune, len(r))
	for i, c := range r {
		out[i] = unicode.ToLower(c)
	}
	return out
}
