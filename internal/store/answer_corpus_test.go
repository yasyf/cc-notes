package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yasyf/cc-notes/internal/gitcmd"
	"github.com/yasyf/cc-notes/internal/gitobj"
	"github.com/yasyf/cc-notes/internal/gittest"
	"github.com/yasyf/cc-notes/model"
)

func corpusAnswer(t *testing.T, s *Store, title, body string, tags []string, anchors []model.Anchor) model.Answer {
	t.Helper()
	value, err := s.CreateExact(t.Context(), []model.Op{model.CreateAnswer{Nonce: model.NewNonce(), Title: title, Body: body, Tags: tags, Anchors: anchors}})
	if err != nil {
		t.Fatal(err)
	}
	return value.(model.Answer)
}

func openCorpus(t *testing.T, s *Store, cache string) *AnswerCorpusCut {
	t.Helper()
	cut, err := s.OpenAnswerCorpus(t.Context(), "test", "main", nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cut.Close(); err != nil {
			t.Error(err)
		}
	})
	return cut
}

func TestAnswerCorpusColdCaptureThenWriteKeepsSelectedTips(t *testing.T) {
	s := initStore(t)
	a := corpusAnswer(t, s, "before", "original\n", []string{"scope:durable", "program:test"}, nil)
	selected, err := s.selectAnswerCorpus(t.Context(), "test", "main", nil)
	if err != nil {
		t.Fatal(err)
	}
	appendOps(t, s, answerRef(a.ID), model.SetTitle{Title: "after"}, model.SetBody{Body: "replacement"})
	cache := t.TempDir()
	cut, err := s.openAnswerCorpusSelection(t.Context(), selected, "test", "main", nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cut.Close() }()
	if got, err := cut.Text(t.Context(), a.ID.Short()); err != nil || got != "# before\n\noriginal\n\n" {
		t.Fatalf("captured text = %q, %v", got, err)
	}
	if cut.Records[0].Tip != a.Head || cut.Generation != selected.generation {
		t.Fatalf("captured metadata = %+v, generation %s", cut.Records, cut.Generation)
	}
	next := openCorpus(t, s, cache)
	if next.Generation == cut.Generation || next.Records[0].Tip == cut.Records[0].Tip {
		t.Fatal("next capture retained a changed tip")
	}
	if got, err := next.Text(t.Context(), a.ID.Short()); err != nil || got != "# after\n\nreplacement\n" {
		t.Fatalf("next text = %q, %v", got, err)
	}
	if got, err := cut.Pick(t.Context(), []string{a.ID.Short()}); err != nil || !reflect.DeepEqual(got, []model.Answer{a}) {
		t.Fatalf("old pick = %+v, %v; want %+v", got, err, a)
	}
}

func TestAnswerCorpusPreopenedWriterAndDirectRefLifecycle(t *testing.T) {
	s := initStore(t)
	writer, err := Open(s.Git.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	a := corpusAnswer(t, writer, "answer", "old", []string{"scope:durable", "program:test"}, nil)
	cache := t.TempDir()
	first := openCorpus(t, s, cache)
	appendOps(t, writer, answerRef(a.ID), model.SetBody{Body: "new"})
	changed := openCorpus(t, s, cache)
	if changed.Generation == first.Generation || changed.work.metadataLoads.Load() != 0 || changed.work.canonicalRefreshes.Load() != 1 || changed.work.payloadWrites.Load() != 1 {
		t.Fatalf("changed work = metadata %d, canonical %d, payload %d", changed.work.metadataLoads.Load(), changed.work.canonicalRefreshes.Load(), changed.work.payloadWrites.Load())
	}
	appendOps(t, writer, answerRef(a.ID), model.RemoveTag{Tag: "program:test"})
	if got := openCorpus(t, s, cache); len(got.Records) != 0 {
		t.Fatalf("removed program label still selected: %+v", got.Records)
	}
	appendOps(t, writer, answerRef(a.ID), model.AddAnchor{Anchor: model.Anchor{Kind: model.AnchorBranch, Value: "main"}})
	anchored := openCorpus(t, s, cache)
	if len(anchored.Records) != 1 {
		t.Fatalf("branch anchor not selected: %+v", anchored.Records)
	}
	appendOps(t, writer, answerRef(a.ID), model.AddSupersededBy{ID: model.EntityID(strings.Repeat("f", 40))})
	if got := openCorpus(t, s, cache); len(got.Records) != 0 {
		t.Fatal("superseded answer selected")
	}
	appendOps(t, writer, answerRef(a.ID), model.RemoveSupersededBy{ID: model.EntityID(strings.Repeat("f", 40))})
	restored := openCorpus(t, s, cache)
	tip := restored.Records[0].Tip
	if err := writer.PublishRef(t.Context(), answerRef(a.ID), "", tip); err != nil {
		t.Fatal(err)
	}
	if got := openCorpus(t, s, cache); len(got.Records) != 0 {
		t.Fatal("deleted ref selected")
	}
	if err := writer.PublishRef(t.Context(), answerRef(a.ID), tip, ""); err != nil {
		t.Fatal(err)
	}
	if got := openCorpus(t, s, cache); got.Generation != restored.Generation || len(got.Records) != 1 {
		t.Fatal("direct ref restore did not restore exact selection")
	}
	appendOps(t, writer, answerRef(a.ID), model.DeleteNote{})
	if got := openCorpus(t, s, cache); len(got.Records) != 0 {
		t.Fatal("tombstoned answer selected")
	}
	if got, err := first.Text(t.Context(), a.ID.Short()); err != nil || got != "# answer\n\nold\n" {
		t.Fatalf("held original = %q, %v", got, err)
	}
}

func TestAnswerCorpusLazyPayloadSurvivesSourcePruneAndReplacement(t *testing.T) {
	s := initStore(t)
	a := corpusAnswer(t, s, "雪🙂", "café\n", []string{"scope:durable", "program:test"}, nil)
	cache := t.TempDir()
	cut := openCorpus(t, s, cache)
	if cut.work.payloadReads.Load() != 0 {
		t.Fatal("open hydrated a payload")
	}
	if err := s.PublishRef(t.Context(), answerRef(a.ID), "", a.Head); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, s.Git.Dir, "reflog", "expire", "--expire=now", "--all")
	gittest.Git(t, s.Git.Dir, "gc", "--prune=now")
	if err := os.RemoveAll(s.cache.dir); err != nil {
		t.Fatal(err)
	}
	fresh, err := Open(s.Git.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fresh.Close() }()
	if _, err := fresh.LoadAt(t.Context(), a.Head); err == nil {
		t.Fatal("pruned source tip remained readable")
	}
	if got, err := cut.Text(t.Context(), a.ID.Short()); err != nil || got != "# 雪🙂\n\ncafé\n\n" {
		t.Fatalf("lazy text after prune = %q, %v", got, err)
	}
	if got, err := cut.Pick(t.Context(), []string{a.ID.Short(), a.ID.Short()}); err != nil || !reflect.DeepEqual(got, []model.Answer{a, a}) {
		t.Fatalf("lazy pick after prune = %+v, %v", got, err)
	}
	if got := openCorpus(t, fresh, cache); len(got.Records) != 0 || got.Generation == cut.Generation {
		t.Fatal("next cut ignored deleted source")
	}
	replaceRepo(t, s.Git.Dir)
	gittest.InitializeEmpty(t, s.Git.Dir)
	replacement, err := Open(s.Git.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = replacement.Close() }()
	if got := openCorpus(t, replacement, cache); got.Binding == cut.Binding {
		t.Fatal("replacement source reused original binding")
	}
	if got, err := cut.Pick(t.Context(), []string{a.ID.Short()}); err != nil || got[0].Body != a.Body {
		t.Fatalf("held pick after source replacement = %+v, %v", got, err)
	}
}

func TestAnswerCorpusMetadataTimeCodecAndUnionOrder(t *testing.T) {
	a := model.EntityID("abcdef0" + strings.Repeat("0", 33))
	b := model.EntityID("abcdef0" + strings.Repeat("1", 33))
	c := model.EntityID(strings.Repeat("0", 40))
	timestamp := time.Date(9999, 12, 31, 23, 59, 58, 100, time.UTC)
	rows := []queryMetadata{
		{StatusRecord: StatusRecord{ID: a, Tip: "a", Labels: []string{"program:test"}, Anchors: []model.Anchor{{Kind: model.AnchorBranch, Value: "main"}}}, UpdatedTime: timestamp},
		{StatusRecord: StatusRecord{ID: b, Tip: "b", Labels: []string{"program:test"}}, UpdatedTime: timestamp.Add(800 * time.Nanosecond)},
		{StatusRecord: StatusRecord{ID: c, Tip: "c", Anchors: []model.Anchor{{Kind: model.AnchorBranch, Value: "main"}}}, UpdatedTime: timestamp.Add(900 * time.Nanosecond)},
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	var restored []queryMetadata
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	selection, err := makeAnswerCorpusSelection("source", "metadata", "test", "main", nil, restored)
	if err != nil {
		t.Fatal(err)
	}
	selected := make([]model.EntityID, 0, len(selection.selected))
	for _, row := range selection.selected {
		selected = append(selected, row.ID)
	}
	if !slices.Equal(selected, []model.EntityID{b, a, c}) || len(selection.records) != 2 || selection.records[0].ID != c || selection.records[1].ID != a || !selection.records[1].UpdatedAt.Equal(timestamp) {
		t.Fatalf("codec/union/prefix order = %v, %+v", selected, selection.records)
	}
	canonical := model.Answer{UpdatedAt: 1700000000}.Meta().UpdatedAt
	if canonical.Nanosecond() != 0 || !canonical.Equal(time.Unix(1700000000, 0)) {
		t.Fatalf("canonical seconds contract changed: %s", canonical)
	}
}

func TestAnswerCorpusEqualMarkdownPreservesCanonicalFieldBoundaries(t *testing.T) {
	s := initStore(t)
	a := corpusAnswer(t, s, "a\n\nb", "c", []string{"scope:durable", "program:test"}, nil)
	b := corpusAnswer(t, s, "a", "b\n\nc", []string{"scope:durable", "program:test"}, nil)
	cut := openCorpus(t, s, t.TempDir())
	if len(cut.Records) != 2 || cut.Records[0].TextDigest != cut.Records[1].TextDigest || cut.work.payloadWrites.Load() != 2 {
		t.Fatalf("equal Markdown payload identities = %+v, writes %d", cut.Records, cut.work.payloadWrites.Load())
	}
	for _, id := range []string{a.ID.Short(), b.ID.Short()} {
		if got, err := cut.Text(t.Context(), id); err != nil || got != "# a\n\nb\n\nc\n" {
			t.Fatalf("shared Markdown = %q, %v", got, err)
		}
	}
	if got, err := cut.Pick(t.Context(), []string{b.ID.Short(), a.ID.Short()}); err != nil || !reflect.DeepEqual(got, []model.Answer{b, a}) {
		t.Fatalf("canonical field boundaries = %+v, %v", got, err)
	}
}

func corpusScaleFixture(t *testing.T, count int) (*Store, model.EntityID) {
	t.Helper()
	s := initStore(t)
	signature := gitobj.Signature{Name: "Fixture", Email: "fixture@example.com", When: time.Unix(1700000000, 0)}
	updates := make([]gitcmd.RefUpdate, 0, count)
	var first model.EntityID
	for i := range count {
		ops := []model.Op{model.CreateAnswer{Nonce: model.NewNonce(), Title: fmt.Sprintf("answer %05d", i), Body: "canonical 🙂 payload", Tags: []string{"scope:durable", "program:test"}}}
		tip, err := s.Repo.WriteOpsCommit(t.Context(), nil, signature, "answer corpus fixture", model.Pack{Lamport: 1, Ops: ops})
		if err != nil {
			t.Fatal(err)
		}
		id := model.EntityID(tip)
		if i == 0 {
			first = id
		}
		updates = append(updates, gitcmd.RefUpdate{Ref: answerRef(id), New: tip})
	}
	if err := s.PublishRefs(t.Context(), updates); err != nil {
		t.Fatal(err)
	}
	return s, first
}

func TestAnswerCorpusWarmAndChangedPayloadWork(t *testing.T) {
	for _, count := range []int{32, 10000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s, _ := corpusScaleFixture(t, count)
			cache := t.TempDir()
			cold := openCorpus(t, s, cache)
			if got := cold.work.canonicalRefreshes.Load(); got != int64(count) || cold.work.payloadWrites.Load() != int64(count) || cold.work.payloadReads.Load() != 0 || cold.work.answerDecodes.Load() != 0 {
				t.Fatalf("cold work = canonical %d writes %d reads %d DTO %d", got, cold.work.payloadWrites.Load(), cold.work.payloadReads.Load(), cold.work.answerDecodes.Load())
			}
			warm := openCorpus(t, s, cache)
			if warm.Generation != cold.Generation || warm.work.metadataLoads.Load() != 0 || warm.work.canonicalRefreshes.Load() != 0 || warm.work.payloadWrites.Load() != 0 || warm.work.payloadReads.Load() != 0 || warm.work.answerDecodes.Load() != 0 {
				t.Fatal("unchanged cut visited canonical payloads")
			}
			id := warm.Records[0].ID
			appendOps(t, s, answerRef(id), model.SetBody{Body: "one changed answer"})
			changed := openCorpus(t, s, cache)
			if changed.Generation == warm.Generation || changed.work.metadataLoads.Load() != 0 || changed.work.canonicalRefreshes.Load() != 1 || changed.work.payloadWrites.Load() != 1 || changed.work.payloadReads.Load() != 0 {
				t.Fatalf("one change work = metadata %d canonical %d writes %d reads %d", changed.work.metadataLoads.Load(), changed.work.canonicalRefreshes.Load(), changed.work.payloadWrites.Load(), changed.work.payloadReads.Load())
			}
			appendOps(t, s, answerRef(id), model.AddTag{Tag: "unrelated-metadata"})
			metadata := openCorpus(t, s, cache)
			if metadata.Generation == changed.Generation || metadata.work.metadataLoads.Load() != 0 || metadata.work.canonicalRefreshes.Load() != 1 || metadata.work.payloadWrites.Load() != 0 || metadata.work.payloadReads.Load() != 0 {
				t.Fatal("metadata-only change rewrote or read payloads")
			}
			if got, err := metadata.Pick(t.Context(), []string{id.Short()}); err != nil || len(got) != 1 || got[0].Body != "one changed answer" || !slices.Contains(got[0].Tags, "unrelated-metadata") {
				t.Fatalf("bounded pick = %+v, %v", got, err)
			}
			if metadata.work.payloadReads.Load() != 1 || metadata.work.answerDecodes.Load() != 1 {
				t.Fatal("pick exceeded one payload/DTO")
			}
			corpusAnswer(t, s, "unselected", "outside", nil, nil)
			if got := openCorpus(t, s, cache); got.Generation != metadata.Generation || got.work.canonicalRefreshes.Load() != 0 || got.work.payloadWrites.Load() != 0 {
				t.Fatal("unselected answer invalidated selected cut")
			}
			t.Logf("N=%d cold canonical=%d; warm metadata=0 canonical=0 payload reads=0 DTO=0; body change canonical=1 writes=1; metadata change canonical=1 writes=0; pick payload=1 DTO=1", count, cold.work.canonicalRefreshes.Load())
		})
	}
}

func TestAnswerCorpusConcurrentColdReadersAndSourceWriter(t *testing.T) {
	s := initStore(t)
	a := corpusAnswer(t, s, "concurrent", "before", []string{"scope:durable", "program:test"}, nil)
	cache := t.TempDir()
	start := make(chan struct{})
	type result struct {
		cut *AnswerCorpusCut
		err error
	}
	results := make(chan result, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			<-start
			cut, err := s.OpenAnswerCorpus(t.Context(), "test", "main", nil, cache)
			results <- result{cut, err}
		})
	}
	close(start)
	workers.Wait()
	close(results)
	var cuts []*AnswerCorpusCut
	defer func() {
		for i := len(cuts) - 1; i >= 0; i-- {
			_ = cuts[i].Close()
		}
	}()
	for result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
		cuts = append(cuts, result.cut)
	}
	if cuts[0].Generation != cuts[1].Generation || cuts[0].work.payloadWrites.Load()+cuts[1].work.payloadWrites.Load() != 1 {
		t.Fatal("cold readers did not publish one complete payload")
	}
	appendOps(t, s, answerRef(a.ID), model.SetBody{Body: "after"})
	next := openCorpus(t, s, cache)
	if got, err := next.Text(t.Context(), a.ID.Short()); err != nil || got != "# concurrent\n\nafter\n" {
		t.Fatalf("concurrent next = %q, %v", got, err)
	}
	for _, cut := range cuts {
		if got, err := cut.Text(t.Context(), a.ID.Short()); err != nil || got != "# concurrent\n\nbefore\n" {
			t.Fatalf("held concurrent cut = %q, %v", got, err)
		}
	}
}

func TestAnswerCorpusErrorsCancellationAndClose(t *testing.T) {
	s := initStore(t)
	a := corpusAnswer(t, s, "empty", "", []string{"scope:durable", "program:test"}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if cut, err := s.OpenAnswerCorpus(ctx, "test", "main", nil, t.TempDir()); cut != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled open = %v, %v", cut, err)
	}
	cache := t.TempDir()
	cut := openCorpus(t, s, cache)
	if got, err := cut.Text(t.Context(), a.ID.Short()); err != nil || got != "# empty\n\n\n" {
		t.Fatalf("empty body text = %q, %v", got, err)
	}
	if got, err := cut.Pick(t.Context(), []string{a.ID.Short(), "unknown"}); got != nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("partial invalid pick = %+v, %v", got, err)
	}
	if _, err := cut.Text(ctx, a.ID.Short()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled text = %v", err)
	}
	cut.Records[0].ID = model.EntityID(strings.Repeat("f", 40))
	if got, err := cut.Pick(t.Context(), []string{a.ID.Short()}); err != nil || got[0].ID != a.ID {
		t.Fatalf("public metadata mutation relabeled words: %+v, %v", got, err)
	}
	if err := cut.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cut.Close(); err != nil || cut.db.Stats().OpenConnections != 0 {
		t.Fatalf("closed handles = %+v, %v", cut.db.Stats(), err)
	}
	if _, err := cut.Text(t.Context(), a.ID.Short()); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("closed text = %v", err)
	}
	if _, err := cut.Pick(t.Context(), nil); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("closed pick = %v", err)
	}
	broken := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(broken, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.OpenAnswerCorpus(t.Context(), "test", "main", nil, broken); got != nil || err == nil {
		t.Fatalf("unavailable owned cache = %v, %v", got, err)
	}
}

func TestAnswerCorpusCacheCorruptionRefusesAndHeldViewStaysExact(t *testing.T) {
	s := initStore(t)
	a := corpusAnswer(t, s, "canonical", "owner words", []string{"scope:durable", "program:test"}, nil)
	cache := t.TempDir()
	cut := openCorpus(t, s, cache)
	files, err := filepath.Glob(filepath.Join(cache, "*.sqlite"))
	if err != nil || len(files) != 1 {
		t.Fatalf("cache files = %v, %v", files, err)
	}
	db, err := sql.Open("sqlite", files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), "UPDATE payload SET body=?", []byte("tampered")); err != nil {
		t.Fatal(err)
	}
	if got, err := cut.Text(t.Context(), a.ID.Short()); err != nil || got != "# canonical\n\nowner words\n" {
		t.Fatalf("held view followed cache writer = %q, %v", got, err)
	}
	corrupt := openCorpus(t, s, cache)
	if got, err := corrupt.Text(t.Context(), a.ID.Short()); got != "" || err == nil {
		t.Fatalf("corrupt words accepted = %q, %v", got, err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE member SET record=?", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if got, err := s.OpenAnswerCorpus(t.Context(), "test", "main", nil, cache); got != nil || err == nil {
		t.Fatalf("inconsistent membership accepted = %v, %v", got, err)
	}
}

func TestAnswerCorpusConnectionWaitsOutABusyDatabase(t *testing.T) {
	s := initStore(t)
	corpusAnswer(t, s, "busy", "body", []string{"scope:durable", "program:test"}, nil)
	cut := openCorpus(t, s, t.TempDir())
	var timeout int64
	if err := cut.tx.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if want := answerCorpusBusyTimeout.Milliseconds(); timeout != want {
		t.Fatalf("corpus busy_timeout = %d ms, want %d ms", timeout, want)
	}
}

func TestAnswerCorpusLabelsSelectionAndValidation(t *testing.T) {
	s := initStore(t)
	both := corpusAnswer(t, s, "owner durable", "body one", []string{"from:owner", "scope:durable"}, nil)
	corpusAnswer(t, s, "owner only", "body two", []string{"from:owner"}, nil)
	corpusAnswer(t, s, "durable only", "body three", []string{"scope:durable"}, nil)
	superseded := corpusAnswer(t, s, "old", "body four", []string{"from:owner", "scope:durable"}, nil)
	appendOps(t, s, answerRef(superseded.ID), model.AddSupersededBy{ID: both.ID})
	deleted := corpusAnswer(t, s, "deleted", "body five", []string{"from:owner", "scope:durable"}, nil)
	appendOps(t, s, answerRef(deleted.ID), model.DeleteNote{})

	cache := t.TempDir()
	if cut, err := s.OpenAnswerCorpus(t.Context(), "test", "", []string{"from:owner"}, cache); cut != nil || err == nil {
		t.Fatalf("labels with program = %v, %v; want error", cut, err)
	}
	if cut, err := s.OpenAnswerCorpus(t.Context(), "", "main", []string{"from:owner"}, cache); cut != nil || err == nil {
		t.Fatalf("labels with branch = %v, %v; want error", cut, err)
	}

	first, err := s.OpenAnswerCorpus(t.Context(), "", "", []string{"scope:durable", "from:owner"}, cache)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	second, err := s.OpenAnswerCorpus(t.Context(), "", "", []string{"from:owner", "scope:durable", "from:owner"}, cache)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	if first.Generation != second.Generation || len(first.Records) != 1 || first.Records[0].ID != both.ID {
		t.Fatalf("labeled cuts = %+v / %+v, want [%s]", first.Records, second.Records, both.ID)
	}
	if second.work.canonicalRefreshes.Load() != 0 || second.work.payloadWrites.Load() != 0 {
		t.Fatalf("reordered duplicate labels did not reuse cache: %+v", &second.work)
	}
	single, err := s.OpenAnswerCorpus(t.Context(), "", "", []string{"from:owner"}, cache)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = single.Close() }()
	if len(single.Records) != 2 || single.Generation == first.Generation {
		t.Fatalf("single label cut = %+v, want 2 records with distinct generation", single.Records)
	}
	files, err := filepath.Glob(filepath.Join(cache, "*.sqlite"))
	if err != nil || len(files) != 2 {
		t.Fatalf("cache files = %v, %v; want 2 distinct files", files, err)
	}
}

func TestAnswerCorpusRetrievalTextChangesDigestAndPayload(t *testing.T) {
	s := initStore(t)
	a := corpusAnswer(t, s, "Spend cap?", "nonraise it by 2500", []string{"scope:durable", "program:test"}, nil)
	cache := t.TempDir()
	before := openCorpus(t, s, cache)
	if got, err := before.Text(t.Context(), a.ID.Short()); err != nil || got != "# Spend cap?\n\nnonraise it by 2500\n" {
		t.Fatalf("before text = %q, %v", got, err)
	}
	rt := "Spend cap: no, raise the spend cap by 2500."
	appendOps(t, s, answerRef(a.ID), model.SetBody{Body: a.Body, KeepBody: true, RetrievalText: &rt})
	after := openCorpus(t, s, cache)
	if after.Generation == before.Generation || after.Records[0].TextDigest == before.Records[0].TextDigest {
		t.Fatalf("retrieval text did not invalidate corpus digest: before=%+v after=%+v", before.Records, after.Records)
	}
	if !after.Records[0].UpdatedAt.Equal(before.Records[0].UpdatedAt) {
		t.Fatalf("retrieval-text-only write moved UpdatedAt: before=%s after=%s", before.Records[0].UpdatedAt, after.Records[0].UpdatedAt)
	}
	if after.work.canonicalRefreshes.Load() != 1 || after.work.payloadWrites.Load() != 1 {
		t.Fatalf("backfill work = canonical %d writes %d", after.work.canonicalRefreshes.Load(), after.work.payloadWrites.Load())
	}
	if got, err := after.Text(t.Context(), a.ID.Short()); err != nil || got != "# Spend cap?\n\nnonraise it by 2500\n\n"+rt+"\n" {
		t.Fatalf("after text = %q, %v", got, err)
	}
	picked, err := after.Pick(t.Context(), []string{a.ID.Short()})
	if err != nil || len(picked) != 1 || picked[0].RetrievalText != rt || picked[0].Body != a.Body || picked[0].UpdatedAt != a.UpdatedAt {
		t.Fatalf("picked = %+v, %v", picked, err)
	}
}
