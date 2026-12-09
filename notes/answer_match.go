package notes

import (
	"cmp"
	"context"
	"math"
	"slices"

	"github.com/yasyf/cc-notes/internal/answermatch"
	"github.com/yasyf/cc-notes/internal/store"
	"github.com/yasyf/cc-notes/model"
)

const (
	bm25K1 = 1.5
	bm25B  = 0.75
)

// AnswerMatch pairs a live answer with its Okapi BM25 relevance score.
type AnswerMatch struct {
	Answer model.Answer
	Score  float64
}

type scoredAnswer struct {
	row   store.AnswerMatchRow
	score float64
}

// MatchAnswers ranks live, unexpired answers matching f.Labels against text with Okapi BM25.
func (c *Client) MatchAnswers(ctx context.Context, text string, f SearchFilter) ([]AnswerMatch, error) {
	terms, queryTF := queryTerms(answermatch.Tokenize(text))
	corpus, err := c.s.IndexedAnswerMatches(ctx, f.Labels, terms)
	if err != nil {
		return nil, err
	}
	found := scoreAnswerMatches(corpus, terms, queryTF, f.Limit)
	if len(found) == 0 {
		return nil, nil
	}
	rows := make([]store.AnswerMatchRow, len(found))
	for i, match := range found {
		rows[i] = match.row
	}
	answers, err := c.s.MaterializeAnswerMatches(ctx, rows)
	if err != nil {
		return nil, err
	}
	matches := make([]AnswerMatch, len(found))
	for i, match := range found {
		matches[i] = AnswerMatch{Answer: answers[i], Score: match.score}
	}
	return matches, nil
}

func queryTerms(tokens []string) ([]string, map[string]int) {
	if len(tokens) == 0 {
		return nil, nil
	}
	terms := make([]string, 0, len(tokens))
	tf := make(map[string]int, len(tokens))
	for _, tok := range tokens {
		if tf[tok] == 0 {
			terms = append(terms, tok)
		}
		tf[tok]++
	}
	return terms, tf
}

func scoreAnswerMatches(corpus store.AnswerMatchCorpus, terms []string, queryTF map[string]int, limit int) []scoredAnswer {
	corpusSize := len(corpus.Answers)
	if len(terms) == 0 || corpusSize == 0 || corpus.TotalTokens == 0 || limit == 0 {
		return nil
	}
	avgdl := float64(corpus.TotalTokens) / float64(corpusSize)
	acc := make([]float32, corpusSize)
	var touched []int
	for _, term := range terms {
		postings := corpus.Postings[term]
		df := len(postings)
		if df == 0 {
			continue
		}
		qtf := float64(queryTF[term])
		idf := math.Log(1 + (float64(corpusSize)-float64(df)+0.5)/(float64(df)+0.5))
		for _, posting := range postings {
			if acc[posting.Row] == 0 {
				touched = append(touched, posting.Row)
			}
			dl := float64(corpus.Answers[posting.Row].TokenCount)
			tf := float64(posting.Frequency)
			tfc := tf / (bm25K1*(1-bm25B+bm25B*dl/avgdl) + tf)
			acc[posting.Row] += float32(qtf * idf * tfc)
		}
	}
	if len(touched) == 0 {
		return nil
	}
	found := make([]scoredAnswer, 0, len(touched))
	for _, row := range touched {
		score := float64(acc[row])
		if score <= 0 {
			continue
		}
		found = append(found, scoredAnswer{row: corpus.Answers[row], score: score})
	}
	slices.SortFunc(found, func(a, b scoredAnswer) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		if c := cmp.Compare(b.row.UpdatedAt, a.row.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.row.ID, b.row.ID)
	})
	if limit > 0 && len(found) > limit {
		found = found[:limit]
	}
	return found
}
