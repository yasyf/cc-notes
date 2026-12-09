package notes

import (
	"cmp"
	"math"
	"slices"

	"github.com/yasyf/cc-notes/internal/answermatch"
	"github.com/yasyf/cc-notes/model"
)

func matchAnswers(answers []model.Answer, text string, limit int) []AnswerMatch {
	tokens := answermatch.Tokenize(text)
	if len(tokens) == 0 || len(answers) == 0 || limit == 0 {
		return nil
	}
	terms, queryTF := queryTerms(tokens)
	docTF := make([]map[string]int, len(answers))
	docLen := make([]int, len(answers))
	df := make(map[string]int)
	totalTokens := 0
	for i, a := range answers {
		docTokens := answermatch.AnswerTokens(a.Title, a.Tags, a.Body, a.RetrievalText)
		docLen[i] = len(docTokens)
		totalTokens += len(docTokens)
		counts := make(map[string]int, len(docTokens))
		for _, tok := range docTokens {
			counts[tok]++
		}
		docTF[i] = counts
		for tok := range counts {
			df[tok]++
		}
	}
	if totalTokens == 0 {
		return nil
	}
	corpusSize := len(answers)
	avgdl := float64(totalTokens) / float64(corpusSize)
	acc := make([]float32, corpusSize)
	for _, term := range terms {
		termDF := df[term]
		if termDF == 0 {
			continue
		}
		qtf := float64(queryTF[term])
		idf := math.Log(1 + (float64(corpusSize)-float64(termDF)+0.5)/(float64(termDF)+0.5))
		for i := range answers {
			tf := docTF[i][term]
			if tf == 0 {
				continue
			}
			dl := float64(docLen[i])
			tfc := float64(tf) / (bm25K1*(1-bm25B+bm25B*dl/avgdl) + float64(tf))
			acc[i] += float32(qtf * idf * tfc)
		}
	}
	found := make([]AnswerMatch, 0, len(answers))
	for i, a := range answers {
		score := float64(acc[i])
		if score <= 0 {
			continue
		}
		found = append(found, AnswerMatch{Answer: a, Score: score})
	}
	if len(found) == 0 {
		return nil
	}
	slices.SortFunc(found, func(a, b AnswerMatch) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Answer.UpdatedAt, a.Answer.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Answer.ID, b.Answer.ID)
	})
	if limit > 0 && len(found) > limit {
		found = found[:limit]
	}
	return found
}
