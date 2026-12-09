// Package answermatch defines lexical tokenization shared by answer ranking and its persistent index.
package answermatch

import "strings"

const matchMinTerm = 3

var matchStopWords = func() map[string]struct{} {
	words := map[string]struct{}{}
	for _, word := range strings.Fields("the and for that with this from you are not but all any can has have was were its our his her him she they them their what when which who how why will would should could into out over been being than then there here just only also more most some such very each both about after before because while where does did done yes get got use used using one two per via own new old") {
		words[word] = struct{}{}
	}
	return words
}()

// IsContentWord reports whether a normalized word passes the stop-word and minimum-length filters.
func IsContentWord(word string) bool {
	_, stop := matchStopWords[word]
	return !stop && len(word) >= matchMinTerm
}
