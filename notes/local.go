package notes

import (
	"cmp"
	"context"
	"slices"

	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/internal/store"
	"github.com/yasyf/cc-notes/model"
)

// LocalEntity is one entity the local policy keeps on this clone. Secluded
// reports whether the negative push refspec already guards it; an entity a
// default covers is secluded on its next write or sync.
type LocalEntity struct {
	Kind     model.Kind
	ID       model.EntityID
	Title    string
	Reason   string
	Secluded bool
}

// LocalEntities lists every entity the local policy keeps on this clone,
// sorted by kind then id. A default never covers an entity a remote already
// tracks.
func (c *Client) LocalEntities(ctx context.Context) ([]LocalEntity, error) {
	if err := c.s.CheckRecords(); err != nil {
		return nil, err
	}
	tips, err := c.s.ManagedTips(ctx, refs.Namespace)
	if err != nil {
		return nil, err
	}
	checker, err := c.s.NewLocalChecker(ctx, false)
	if err != nil {
		return nil, err
	}
	secluded, err := c.s.Secluded()
	if err != nil {
		return nil, err
	}
	published, publishedByRemote, err := c.publishedRefs(ctx)
	if err != nil {
		return nil, err
	}
	var out []LocalEntity
	for ref := range tips {
		parsed, err := refs.Parse(ref)
		if err != nil {
			return nil, err
		}
		snap, err := c.s.Load(ctx, ref)
		if err != nil {
			return nil, err
		}
		meta := snap.Meta()
		reason, err := checker.RepoReason(ctx, meta, func(remote string) (bool, error) {
			return publishedByRemote[remote][ref], nil
		})
		if err != nil {
			return nil, err
		}
		if _, remoteAnswer := store.RemoteAnswerName(reason); !remoteAnswer && store.Defaulted(reason) && published[ref] {
			continue
		}
		if reason != "" {
			out = append(out, LocalEntity{Kind: parsed.Kind, ID: parsed.ID, Title: meta.Title, Reason: reason, Secluded: secluded[ref]})
		}
	}
	slices.SortFunc(out, func(a, b LocalEntity) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// WithheldEntity is one entity a local default keeps off every remote, and why.
type WithheldEntity struct {
	Kind   model.Kind
	ID     model.EntityID
	Reason string
}

func (c *Client) publishedRefs(ctx context.Context) (anyPublished map[string]bool, byRemote map[string]map[string]bool, err error) {
	tracked, err := c.s.RecordsGit.Refs(ctx, "refs/cc-notes-sync/")
	if err != nil {
		return nil, nil, err
	}
	anyPublished = map[string]bool{}
	byRemote = map[string]map[string]bool{}
	for name := range tracked {
		if remote, canonical, err := refs.ParseTracking(name); err == nil {
			anyPublished[canonical] = true
			if byRemote[remote] == nil {
				byRemote[remote] = map[string]bool{}
			}
			byRemote[remote][canonical] = true
		}
	}
	return anyPublished, byRemote, nil
}

func (c *Client) defaultedEntities(ctx context.Context, prefix string) ([]WithheldEntity, error) {
	secluded, err := c.s.Secluded()
	if err != nil {
		return nil, err
	}
	tips, err := c.s.ManagedTips(ctx, prefix)
	if err != nil {
		return nil, err
	}
	policy, err := c.s.LocalPolicy(ctx)
	if err != nil {
		return nil, err
	}
	published, _, err := c.publishedRefs(ctx)
	if err != nil {
		return nil, err
	}
	var out []WithheldEntity
	for ref := range tips {
		if !secluded[ref] || published[ref] {
			continue
		}
		snap, err := c.s.Load(ctx, ref)
		if err != nil {
			return nil, err
		}
		reason := policy.Reason(snap.Meta())
		if !store.NoticeableDefault(reason) {
			continue
		}
		parsed, err := refs.Parse(ref)
		if err != nil {
			return nil, err
		}
		out = append(out, WithheldEntity{Kind: parsed.Kind, ID: parsed.ID, Reason: reason})
	}
	slices.SortFunc(out, func(a, b WithheldEntity) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// SetLocal labels the entity local, keeping it on this clone, or removes that
// label and labels it synced, publishing it past every default. It returns
// why the entity stays local afterwards, "" once it syncs.
func (c *Client) SetLocal(ctx context.Context, kind model.Kind, id model.EntityID, local bool) (string, error) {
	ops := []model.Op{labelOp(kind, store.LocalLabel, true)}
	if !local {
		ops = []model.Op{labelOp(kind, store.LocalLabel, false), labelOp(kind, store.SyncedLabel, true)}
	}
	snap, err := c.s.Append(ctx, refs.For(kind, id), ops)
	if err != nil {
		return "", err
	}
	policy, err := c.s.LocalPolicy(ctx)
	if err != nil {
		return "", err
	}
	return policy.Reason(snap.Meta()), nil
}

func labelOp(kind model.Kind, label string, add bool) model.Op {
	switch kind {
	case model.KindNote, model.KindDoc, model.KindLog, model.KindInvestigation, model.KindAnswer:
		if add {
			return model.AddTag{Tag: label}
		}
		return model.RemoveTag{Tag: label}
	default:
		if add {
			return model.AddLabel{Label: label}
		}
		return model.RemoveLabel{Label: label}
	}
}
