package notes

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/store"
	"github.com/yasyf/cc-notes/model"
)

// AnswerSpec is the input to CreateAnswer. It mirrors NoteSpec plus
// RetrievalText, a typo-fixed restatement of the question and answer used for
// matching.
type AnswerSpec struct {
	Title         string
	Body          string
	RetrievalText string
	Tags          []string
	Anchors       AnchorSpec
	Attachments   []model.Attachment
}

// AnswerEdit is the field mask for EditAnswer. It mirrors NoteEdit plus
// RetrievalText.
type AnswerEdit struct {
	Title              *string
	Body               *string
	RetrievalText      *string
	AddTags            []string
	RemoveTags         []string
	AddAnchors         AnchorSpec
	RemoveAnchors      AnchorSpec
	Attachments        []model.Attachment
	ReplaceAttachments []model.Attachment
	RemoveAttachments  []string
}

func (e AnswerEdit) empty() bool {
	return e.Title == nil && e.Body == nil && e.RetrievalText == nil &&
		len(e.AddTags) == 0 && len(e.RemoveTags) == 0 &&
		e.AddAnchors.isEmpty() && e.RemoveAnchors.isEmpty() &&
		len(e.Attachments) == 0 && len(e.ReplaceAttachments) == 0 && len(e.RemoveAttachments) == 0
}

// AnswerReview pairs a flagged answer with its review verdict.
type AnswerReview struct {
	Answer  model.Answer
	Verdict Verdict
}

// CreateAnswer roots an answer from spec, born verified against current HEAD,
// mirroring CreateNote: spec.Title is the question and spec.Body the chosen
// answer.
func (c *Client) CreateAnswer(ctx context.Context, spec AnswerSpec) (model.Answer, bool, error) {
	commits, err := c.resolveCommits(ctx, spec.Anchors.Commits)
	if err != nil {
		return model.Answer{}, false, err
	}
	anchors := buildAnchors(AnchorSpec{Commits: commits, Paths: spec.Anchors.Paths, Dirs: spec.Anchors.Dirs, Branches: spec.Anchors.Branches})
	ops := make([]model.Op, 0, 1+len(spec.Attachments))
	ops = append(ops, model.CreateAnswer{
		Nonce:         model.NewNonce(),
		Title:         spec.Title,
		Body:          spec.Body,
		RetrievalText: spec.RetrievalText,
		Tags:          model.WireTags(spec.Tags),
		Anchors:       anchors,
	})
	ops = append(ops, attachmentAddOps(spec.Attachments)...)
	snap, reused, err := c.createDocument(ctx, ops)
	if err != nil {
		return model.Answer{}, false, err
	}
	return snap.(model.Answer), reused, nil
}

// EditAnswer applies the mask to the answer, mirroring EditNote.
func (c *Client) EditAnswer(ctx context.Context, id model.EntityID, edit AnswerEdit) (model.Answer, error) {
	if edit.empty() {
		return model.Answer{}, ErrEmptyEdit
	}
	addAnchors, err := c.resolveAnchors(ctx, edit.AddAnchors)
	if err != nil {
		return model.Answer{}, err
	}
	answer, err := c.Answer(ctx, id)
	if err != nil {
		return model.Answer{}, err
	}
	if err := checkAttachmentCollisions(answer.Attachments, edit.Attachments); err != nil {
		return model.Answer{}, err
	}
	buildOps := func(current model.Answer) []model.Op {
		var ops []model.Op
		if edit.Title != nil {
			ops = append(ops, model.SetTitle{Title: *edit.Title})
		}
		if edit.Body != nil {
			ops = append(ops, model.SetBody{Body: *edit.Body, RetrievalText: edit.RetrievalText})
		} else if edit.RetrievalText != nil {
			ops = append(ops, model.SetBody{Body: current.Body, KeepBody: true, RetrievalText: edit.RetrievalText})
		}
		return appendEditOps(ops, edit.AddTags, edit.RemoveTags, addAnchors, edit.RemoveAnchors, edit.RemoveAttachments, edit.Attachments, edit.ReplaceAttachments)
	}
	var snap model.Snapshot
	if edit.Body == nil && edit.RetrievalText != nil {
		snap, err = c.s.AppendFrom(ctx, refs.For(model.KindAnswer, id), func(current model.Snapshot) ([]model.Op, error) {
			return buildOps(current.(model.Answer)), nil
		})
	} else {
		snap, err = c.s.Append(ctx, refs.For(model.KindAnswer, id), buildOps(answer))
	}
	if err != nil {
		return model.Answer{}, err
	}
	return snap.(model.Answer), nil
}

// RemoveAnswer tombstones the answer, returning the folded snapshot.
func (c *Client) RemoveAnswer(ctx context.Context, id model.EntityID) (model.Answer, error) {
	return c.appendAnswer(ctx, id, []model.Op{model.DeleteNote{}})
}

// VerifyAnswer re-witnesses the answer against current HEAD, mirroring
// VerifyNote.
func (c *Client) VerifyAnswer(ctx context.Context, id model.EntityID) (model.Answer, error) {
	answer, err := c.Answer(ctx, id)
	if err != nil {
		return model.Answer{}, err
	}
	snap, err := c.reVerify(ctx, answer)
	if err != nil {
		return model.Answer{}, err
	}
	return snap.(model.Answer), nil
}

// SupersedeAnswer records that the answer by replaces id, mirroring
// SupersedeNote.
func (c *Client) SupersedeAnswer(ctx context.Context, id, by model.EntityID) (model.Answer, error) {
	if id == by {
		return model.Answer{}, ErrSelfSupersede
	}
	if _, err := c.Answer(ctx, by); err != nil {
		return model.Answer{}, err
	}
	return c.appendAnswer(ctx, id, []model.Op{model.AddSupersededBy{ID: by}})
}

// UnsupersedeAnswer clears the edge recording that by replaces id.
func (c *Client) UnsupersedeAnswer(ctx context.Context, id, by model.EntityID) (model.Answer, error) {
	if _, err := c.Answer(ctx, by); err != nil {
		return model.Answer{}, err
	}
	return c.appendAnswer(ctx, id, []model.Op{model.RemoveSupersededBy{ID: by}})
}

// ExpireAnswer flags the answer out-of-date with an optional reason.
func (c *Client) ExpireAnswer(ctx context.Context, id model.EntityID, reason string) (model.Answer, error) {
	return c.appendAnswer(ctx, id, []model.Op{model.MarkStale{Reason: reason}})
}

// UnexpireAnswer clears the answer's out-of-date flag.
func (c *Client) UnexpireAnswer(ctx context.Context, id model.EntityID) (model.Answer, error) {
	return c.appendAnswer(ctx, id, []model.Op{model.ClearStale{}})
}

func (c *Client) appendAnswer(ctx context.Context, id model.EntityID, ops []model.Op) (model.Answer, error) {
	snap, err := c.s.Append(ctx, refs.For(model.KindAnswer, id), ops)
	if err != nil {
		return model.Answer{}, err
	}
	return snap.(model.Answer), nil
}

// Answers folds the answer set the filter selects and returns it in
// UpdatedAt-desc, id-asc order. A repeat call over unchanged answer refs and
// the same filter reads the stored result instead of folding every answer.
func (c *Client) Answers(ctx context.Context, f DocumentFilter) ([]model.Answer, error) {
	if len(f.Labels) > 0 {
		answers, hit, err := c.s.IndexedAnswers(ctx, f.Labels, store.ListOpts{IncludeDeleted: f.IncludeTombstoned, IncludeSuperseded: f.IncludeSuperseded})
		if err != nil {
			return nil, err
		}
		if hit {
			return filteredAnswers(answers, f), nil
		}
	}
	variant, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	return store.CachedList(ctx, c.s, model.KindAnswer, variant, func(s *store.Store) ([]model.Answer, error) {
		answers, err := s.ListAnswers(ctx, f.IncludeTombstoned, f.IncludeSuperseded)
		if err != nil {
			return nil, err
		}
		return filteredAnswers(answers, f), nil
	})
}

func filteredAnswers(answers []model.Answer, f DocumentFilter) []model.Answer {
	answers = slices.DeleteFunc(answers, func(a model.Answer) bool {
		return !matchesFilter(a.Tags, a.Anchors, f)
	})
	sortDocuments(answers)
	return answers
}

// SearchAnswers ranks the live answer set against query, mirroring SearchNotes:
// the question matches at the title tier and the answer at the body tier.
func (c *Client) SearchAnswers(ctx context.Context, query string, f SearchFilter) ([]model.Answer, error) {
	answers, err := c.s.SearchAnswerCandidates(ctx, searchTerms(query, f.Phrase))
	if err != nil {
		return nil, err
	}
	return rankDocuments(answers, query, f, answerRanker), nil
}

var answerRanker = documentRanker[model.Answer]{
	tags:    func(a model.Answer) []string { return a.Tags },
	author:  func(a model.Answer) string { return string(a.Author) },
	anchors: func(a model.Answer) []model.Anchor { return a.Anchors },
	tier: func(a model.Answer, q string) int {
		return textTier(a.Title, a.Tags, []string{a.Body, a.RetrievalText}, q)
	},
}

// ReviewAnswers folds the answer review set and returns each flagged answer
// with its verdict, mirroring ReviewNotes.
func (c *Client) ReviewAnswers(ctx context.Context, staleAfter time.Duration) ([]AnswerReview, error) {
	all, err := c.s.ListAnswers(ctx, false, true)
	if err != nil {
		return nil, err
	}
	head, err := c.head(ctx)
	if err != nil {
		return nil, err
	}
	return c.reviewAnswers(ctx, all, head, staleAfter, memoAncestry(c.judgeVia(c.s.Git.ResolveCommit)))
}

func (c *Client) reviewAnswers(ctx context.Context, all []model.Answer, head model.SHA, staleAfter time.Duration, judge ancestryJudge) ([]AnswerReview, error) {
	now := time.Now()
	exists := existsSet(all, func(a model.Answer) model.EntityID { return a.ID })
	var out []AnswerReview
	for _, a := range all {
		if len(a.SupersededBy) > 0 {
			if supersedeDangling(a.SupersededBy, exists) {
				out = append(out, AnswerReview{Answer: a, Verdict: VerdictDangling})
			}
			continue
		}
		verdict, err := c.verdictOf(ctx, head, freshFromAnswer(a), now, staleAfter, false, judge)
		if err != nil {
			return nil, err
		}
		if verdict != "" {
			out = append(out, AnswerReview{Answer: a, Verdict: verdict})
		}
	}
	return out, nil
}

// AnswerVerdict computes a's single review verdict against live content,
// mirroring NoteVerdict.
func (c *Client) AnswerVerdict(ctx context.Context, a model.Answer, staleAfter time.Duration, worktree bool) (Verdict, error) {
	head, err := c.head(ctx)
	if err != nil {
		return "", err
	}
	return c.verdictOf(ctx, head, freshFromAnswer(a), time.Now(), staleAfter, worktree, c.judgeVia(c.s.Git.ResolveCommit))
}

// AnswerSuperseders returns the ids of answers that supersede id, sorted.
func (c *Client) AnswerSuperseders(ctx context.Context, id model.EntityID) ([]model.EntityID, error) {
	if incoming, hit, err := c.s.IndexedSuperseders(ctx, model.KindAnswer, id); err != nil || hit {
		return incoming, err
	}
	all, err := c.s.ListAnswers(ctx, false, true)
	if err != nil {
		return nil, err
	}
	return superseders(all, answerSupersedeEdge, id), nil
}

// AnswerSupersedeHeads walks the answer supersede edge transitively from id,
// mirroring NoteSupersedeHeads.
func (c *Client) AnswerSupersedeHeads(ctx context.Context, id model.EntityID) ([]model.EntityID, error) {
	if heads, hit, err := c.s.IndexedSupersedeHeads(ctx, model.KindAnswer, id); err != nil || hit {
		return heads, err
	}
	all, err := c.s.ListAnswers(ctx, false, true)
	if err != nil {
		return nil, err
	}
	return supersedeHeads(all, answerSupersedeEdge, id), nil
}

// AnswerSupersession returns the sorted incoming superseders and terminal
// supersede targets from one capture of the live and superseded answers.
func (c *Client) AnswerSupersession(ctx context.Context, id model.EntityID) ([]model.EntityID, []model.EntityID, error) {
	if incoming, heads, hit, err := c.s.IndexedSupersession(ctx, model.KindAnswer, id); err != nil || hit {
		return incoming, heads, err
	}
	all, err := c.s.ListAnswers(ctx, false, true)
	if err != nil {
		return nil, nil, err
	}
	return superseders(all, answerSupersedeEdge, id), supersedeHeads(all, answerSupersedeEdge, id), nil
}

func answerSupersedeEdge(a model.Answer) (model.EntityID, []model.EntityID) {
	return a.ID, a.SupersededBy
}

func freshFromAnswer(a model.Answer) freshDocument {
	return freshDocument{Anchors: a.Anchors, Witness: a.Witness, VerifiedAt: a.VerifiedAt, StaleAt: a.StaleAt, SupersededBy: a.SupersededBy}
}
