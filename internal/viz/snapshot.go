package viz

import (
	"context"
	"sort"

	"github.com/yasyf/cc-notes/model"
)

// Snapshot is a self-contained JSON payload combining the repository graph with
// a task/sprint/project/plan DAG and per-entity path/dir anchors so headless
// surfaces such as Cursor Canvas can render boards without running the loopback
// HTTP server.
type Snapshot struct {
	Repo     RepoInfo        `json:"repo"`
	Lanes    []Lane          `json:"lanes"`
	Events   []Event         `json:"events"`
	Entities []EntitySummary `json:"entities"`
	DAG      DAG             `json:"dag"`
	Anchors  []EntityAnchors `json:"anchors"`
}

// DAG holds the directed dependency and grouping graph over live tasks,
// sprints, projects, and plans.
type DAG struct {
	Nodes []DAGNode `json:"nodes"`
	Edges []DAGEdge `json:"edges"`
}

// DAGNode is one task, sprint, project, or plan vertex in the snapshot DAG.
type DAGNode struct {
	ID       model.EntityID `json:"id"`
	Short    string         `json:"short"`
	Kind     string         `json:"kind"`
	Title    string         `json:"title"`
	Status   string         `json:"status,omitempty"`
	Branch   string         `json:"branch,omitempty"`
	Priority int            `json:"priority,omitempty"`
	Assignee string         `json:"assignee,omitempty"`
}

// DAGEdge is one directed relation in the snapshot DAG: "blocks" (blocker ->
// blocked task), "parent" (parent -> child task), "sprint", "project", or
// "plan" (group -> member).
type DAGEdge struct {
	From model.EntityID `json:"from"`
	To   model.EntityID `json:"to"`
	Kind string         `json:"kind"`
}

// EntityAnchors holds the repository file and directory anchors attached to one
// live entity so a UI can open anchored paths directly.
type EntityAnchors struct {
	ID    model.EntityID `json:"id"`
	Short string         `json:"short"`
	Kind  string         `json:"kind"`
	Title string         `json:"title"`
	Paths []string       `json:"paths,omitempty"`
	Dirs  []string       `json:"dirs,omitempty"`
}

// Snapshot assembles the graph plus live DAG and path/dir anchor indexes in one
// pass. since follows Builder.Graph's window semantics (0 = default window).
func (b *Builder) Snapshot(ctx context.Context, since int64) (*Snapshot, error) {
	g, err := b.Graph(ctx, since)
	if err != nil {
		return nil, err
	}
	dag, anchors, err := b.buildCanvasIndexes(ctx)
	if err != nil {
		return nil, err
	}
	return &Snapshot{
		Repo:     g.Repo,
		Lanes:    g.Lanes,
		Events:   g.Events,
		Entities: g.Entities,
		DAG:      dag,
		Anchors:  anchors,
	}, nil
}

func (b *Builder) buildCanvasIndexes(ctx context.Context) (DAG, []EntityAnchors, error) {
	tasks, err := b.store.ListTasks(ctx)
	if err != nil {
		return DAG{}, nil, err
	}
	sprints, err := b.store.ListSprints(ctx)
	if err != nil {
		return DAG{}, nil, err
	}
	projects, err := b.store.ListProjects(ctx)
	if err != nil {
		return DAG{}, nil, err
	}
	plans, err := b.store.ListPlans(ctx)
	if err != nil {
		return DAG{}, nil, err
	}
	notes, err := b.store.ListNotes(ctx, false, true)
	if err != nil {
		return DAG{}, nil, err
	}
	docs, err := b.store.ListDocs(ctx, false, true)
	if err != nil {
		return DAG{}, nil, err
	}
	logs, err := b.store.ListLogs(ctx, false)
	if err != nil {
		return DAG{}, nil, err
	}
	runbooks, err := b.store.ListRunbooks(ctx)
	if err != nil {
		return DAG{}, nil, err
	}
	investigations, err := b.store.ListInvestigations(ctx)
	if err != nil {
		return DAG{}, nil, err
	}
	answers, err := b.store.ListAnswers(ctx, false, true)
	if err != nil {
		return DAG{}, nil, err
	}
	ledgers, err := b.store.ListLedgers(ctx)
	if err != nil {
		return DAG{}, nil, err
	}

	nodes := make([]DAGNode, 0, len(tasks)+len(sprints)+len(projects)+len(plans))
	edges := make([]DAGEdge, 0)
	live := make(map[model.EntityID]bool, len(tasks)+len(sprints)+len(projects)+len(plans))

	for _, p := range projects {
		live[p.ID] = true
		nodes = append(nodes, DAGNode{
			ID:     p.ID,
			Short:  p.ID.Short(),
			Kind:   entityProject,
			Title:  p.Title,
			Status: string(p.Status),
		})
	}
	for _, sp := range sprints {
		live[sp.ID] = true
		nodes = append(nodes, DAGNode{
			ID:     sp.ID,
			Short:  sp.ID.Short(),
			Kind:   entitySprint,
			Title:  sp.Title,
			Status: string(sp.Status),
		})
	}
	for _, pl := range plans {
		live[pl.ID] = true
		nodes = append(nodes, DAGNode{
			ID:     pl.ID,
			Short:  pl.ID.Short(),
			Kind:   entityPlan,
			Title:  pl.Title,
			Status: string(pl.Status),
		})
	}
	for _, t := range tasks {
		live[t.ID] = true
		nodes = append(nodes, DAGNode{
			ID:       t.ID,
			Short:    t.ID.Short(),
			Kind:     entityTask,
			Title:    t.Title,
			Status:   string(t.Status),
			Branch:   string(t.Branch),
			Priority: int(t.Priority),
			Assignee: string(t.Assignee),
		})
	}

	for _, sp := range sprints {
		if sp.Project != "" && live[sp.Project] {
			edges = append(edges, DAGEdge{From: sp.Project, To: sp.ID, Kind: "project"})
		}
	}
	for _, t := range tasks {
		for _, blocker := range t.BlockedBy {
			if live[blocker] {
				edges = append(edges, DAGEdge{From: blocker, To: t.ID, Kind: "blocks"})
			}
		}
		if t.Parent != "" && live[t.Parent] {
			edges = append(edges, DAGEdge{From: t.Parent, To: t.ID, Kind: "parent"})
		}
		if t.Sprint != "" && live[t.Sprint] {
			edges = append(edges, DAGEdge{From: t.Sprint, To: t.ID, Kind: "sprint"})
		}
		if t.Project != "" && live[t.Project] {
			edges = append(edges, DAGEdge{From: t.Project, To: t.ID, Kind: "project"})
		}
		if t.Plan != "" && live[t.Plan] {
			edges = append(edges, DAGEdge{From: t.Plan, To: t.ID, Kind: "plan"})
		}
	}

	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Kind != nodes[j].Kind {
			return nodes[i].Kind < nodes[j].Kind
		}
		return nodes[i].ID < nodes[j].ID
	})
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].Kind != edges[j].Kind {
			return edges[i].Kind < edges[j].Kind
		}
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})

	anchors := make([]EntityAnchors, 0)
	addAnchors := func(id model.EntityID, kind, title string, raw []model.Anchor) {
		var paths, dirs []string
		for _, a := range raw {
			switch a.Kind {
			case model.AnchorPath:
				paths = append(paths, a.Value)
			case model.AnchorDir:
				dirs = append(dirs, a.Value)
			}
		}
		if len(paths) == 0 && len(dirs) == 0 {
			return
		}
		sort.Strings(paths)
		sort.Strings(dirs)
		anchors = append(anchors, EntityAnchors{
			ID:    id,
			Short: id.Short(),
			Kind:  kind,
			Title: title,
			Paths: paths,
			Dirs:  dirs,
		})
	}
	for _, n := range notes {
		addAnchors(n.ID, entityNote, n.Title, n.Anchors)
	}
	for _, d := range docs {
		addAnchors(d.ID, entityDoc, d.Title, d.Anchors)
	}
	for _, l := range logs {
		addAnchors(l.ID, entityLog, l.Title, l.Anchors)
	}
	for _, t := range tasks {
		addAnchors(t.ID, entityTask, t.Title, t.Anchors)
	}
	for _, r := range runbooks {
		addAnchors(r.ID, entityRunbook, r.Title, r.Anchors)
	}
	for _, inv := range investigations {
		addAnchors(inv.ID, entityInvestigation, inv.Title, inv.Anchors)
	}
	for _, pl := range plans {
		addAnchors(pl.ID, entityPlan, pl.Title, pl.Anchors)
	}
	for _, a := range answers {
		addAnchors(a.ID, entityAnswer, a.Title, a.Anchors)
	}
	for _, ld := range ledgers {
		addAnchors(ld.ID, entityLedger, ld.Title, ld.Anchors)
	}
	sort.Slice(anchors, func(i, j int) bool {
		if anchors[i].Kind != anchors[j].Kind {
			return anchors[i].Kind < anchors[j].Kind
		}
		return anchors[i].ID < anchors[j].ID
	})

	return DAG{Nodes: nodes, Edges: edges}, anchors, nil
}
