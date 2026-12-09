package answermatch

import (
	"regexp"
	"strings"
)

var tokenRe = regexp.MustCompile(`[a-z0-9]+`)

// Tokenize splits text into lowercase runs of letters and digits for BM25 ranking.
func Tokenize(text string) []string {
	return tokenRe.FindAllString(strings.ToLower(text), -1)
}

// AnswerTokens returns the BM25 tokens for an answer's question, labels, body, and retrieval text.
func AnswerTokens(title string, tags []string, body, retrievalText string) []string {
	tokens := Tokenize(title)
	for _, tag := range tags {
		tokens = append(tokens, Tokenize(tag)...)
	}
	tokens = append(tokens, Tokenize(body)...)
	return append(tokens, Tokenize(retrievalText)...)
}
