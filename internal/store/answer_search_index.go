package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"

	"github.com/yasyf/cc-notes/internal/fold"
	"github.com/yasyf/cc-notes/internal/gitobj"
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

const (
	answerSearchIndexSubdir   = "cc-notes"
	answerSearchSchemaVersion = 1
	answerSearchBusyTimeout   = 30 * time.Second
	answerSearchMaxFTSRunes   = 32

	queryAnswerSearchAll        = `SELECT rowid, folded, skipped_ops FROM answers WHERE live = 1`
	queryAnswerSearchFTS        = `SELECT answers.rowid, answers.folded, answers.skipped_ops FROM answers_fts JOIN answers ON answers.rowid = answers_fts.rowid WHERE answers_fts MATCH ?`
	queryAnswerSearchScan       = `SELECT answers.rowid, answers.folded, answers.skipped_ops FROM answers_fts JOIN answers ON answers.rowid = answers_fts.rowid WHERE instr(answers_fts.title, ?) > 0 OR instr(answers_fts.tags, ?) > 0 OR instr(answers_fts.body, ?) > 0 OR instr(answers_fts.retrieval_text, ?) > 0`
	queryAnswerSearchUpsertMeta = `INSERT OR REPLACE INTO meta(singleton, schema_version, binding, fold_generation, epoch, generation) VALUES (1, ?, ?, ?, ?, ?)`
)

var answerSearchSchemaDDL = []string{
	`DROP TABLE IF EXISTS answers_fts`,
	`DROP TABLE IF EXISTS answers`,
	`DROP TABLE IF EXISTS meta`,
	`CREATE TABLE meta(singleton INTEGER PRIMARY KEY CHECK(singleton = 1), schema_version INTEGER NOT NULL, binding TEXT NOT NULL, fold_generation TEXT NOT NULL, epoch TEXT NOT NULL, generation TEXT NOT NULL)`,
	`CREATE TABLE answers(rowid INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, tip TEXT NOT NULL, live INTEGER NOT NULL, folded BLOB, skipped_ops INTEGER NOT NULL DEFAULT 0)`,
	`CREATE VIRTUAL TABLE answers_fts USING fts5(title, tags, body, retrieval_text, tokenize='trigram case_sensitive 1')`,
}

type answerSearchState struct {
	binding    string
	epoch      string
	generation uint64
	tips       map[model.EntityID]model.SHA
}

type answerSearchMeta struct {
	schemaVersion  int
	binding        string
	foldGeneration string
	epoch          string
	generation     string
}

func (m answerSearchMeta) compatibleSchema(state answerSearchState) bool {
	return m.schemaVersion == answerSearchSchemaVersion && m.binding == state.binding && m.foldGeneration == foldCacheGeneration
}

func (m answerSearchMeta) matchesState(state answerSearchState) bool {
	return m.compatibleSchema(state) && m.epoch == state.epoch && m.generation == strconv.FormatUint(state.generation, 10)
}

type answerSearchRow struct {
	rowid int64
	tip   model.SHA
	live  bool
}

func (s *Store) searchIndexPath(kind model.Kind) string {
	return filepath.Join(s.recordsCommonDir, answerSearchIndexSubdir, string(kind)+"-search-v1.sqlite")
}

// SearchAnswerCandidates returns live answers matching at least one term in
// terms, served from a per-store SQLite FTS5 trigram index synced lazily
// against the authority's answer generation.
func (s *Store) SearchAnswerCandidates(ctx context.Context, terms []string) ([]model.Answer, error) {
	return SearchCandidates[model.Answer](ctx, s, model.KindAnswer, terms)
}

// SearchCandidates returns live snapshots of kind matching at least one term in
// terms, served from a per-kind SQLite FTS5 trigram index synced lazily against
// the authority's metadata generation.
func SearchCandidates[T model.Snapshot](ctx context.Context, s *Store, kind model.Kind, terms []string) ([]T, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.pins != nil {
		return listSearchable[T](ctx, s, kind)
	}
	fromRefs, err := s.tipsFromRefs()
	if err != nil {
		return nil, err
	}
	if fromRefs {
		return listSearchable[T](ctx, s, kind)
	}
	if err := s.CheckRecords(); err != nil {
		return nil, err
	}
	if len(terms) == 0 {
		return nil, nil
	}
	state, err := s.readSearchState(ctx, kind, false)
	if err != nil {
		return nil, err
	}
	path, err := filepath.Abs(s.searchIndexPath(kind))
	if err != nil {
		return nil, err
	}
	candidates, hit, err := tryQuerySearchIndex[T](ctx, path, state, terms)
	if err != nil || hit {
		return candidates, err
	}
	return syncAndQuerySearchIndex[T](ctx, s, kind, path, terms)
}

func listSearchable[T model.Snapshot](ctx context.Context, s *Store, kind model.Kind) ([]T, error) {
	all, err := s.ListSnapshots(ctx, kind, ListOpts{})
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(all))
	for _, snap := range all {
		if searchableLive(snap) {
			out = append(out, snap.(T))
		}
	}
	return out, nil
}

func searchableLive(snap model.Snapshot) bool {
	if !keepInList(snap.Meta(), ListOpts{}) {
		return false
	}
	if rb, ok := snap.(model.Runbook); ok {
		return rb.Status == model.RunbookActive
	}
	return true
}

func (s *Store) readSearchState(ctx context.Context, kind model.Kind, withTips bool) (answerSearchState, error) {
	state, hit, err := indexedMetadataQuery(ctx, s, kind, func(tx *bolt.Tx, source queryMetadataSource) (answerSearchState, error) {
		bucket := queryMetadataBinding(tx, source.binding)
		if bucket == nil {
			return answerSearchState{binding: source.binding}, nil
		}
		current, err := readQueryGeneration(queryGenerationBinding(tx, source.binding), queryCurrentRoot)
		if err != nil {
			return answerSearchState{}, err
		}
		var epoch string
		if kind == model.KindAnswer {
			epoch, _, _, _ = readAnswerFeedHeader(bucket)
		} else {
			info, err := os.Stat(managed.Path(s.recordsCommonDir))
			if err != nil {
				return answerSearchState{}, err
			}
			dev, ino := gitobj.FileID(info)
			epoch = fmt.Sprintf("%d:%d", dev, ino)
		}
		st := answerSearchState{binding: source.binding, epoch: epoch, generation: current.Number}
		if withTips {
			if tipsBucket := queryMetadataKindTips(tx, source.binding, kind); tipsBucket != nil {
				tips := make(map[model.EntityID]model.SHA, tipsBucket.Stats().KeyN)
				if err := tipsBucket.ForEach(func(k, v []byte) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					if len(v) < 2 {
						return managed.ErrReindex
					}
					tips[model.EntityID(k)] = model.SHA(v[1:])
					return nil
				}); err != nil {
					return answerSearchState{}, err
				}
				st.tips = tips
			}
		}
		return st, ctx.Err()
	})
	if err != nil {
		return answerSearchState{}, err
	}
	if !hit {
		return answerSearchState{}, errors.New("search authority metadata is unavailable or inconsistent")
	}
	return state, nil
}

func openAnswerSearchDB(path string) (*sql.DB, error) {
	uri := url.URL{
		Scheme:   "file",
		Path:     path,
		RawQuery: url.Values{"_pragma": {fmt.Sprintf("busy_timeout(%d)", answerSearchBusyTimeout.Milliseconds())}}.Encode(),
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func tryQuerySearchIndex[T model.Snapshot](ctx context.Context, path string, state answerSearchState, terms []string) (candidates []T, hit bool, err error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && info.Size() == 0) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	db, err := openAnswerSearchDB(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	meta, ok, err := readAnswerSearchMeta(ctx, tx)
	if err != nil || !ok || !meta.matchesState(state) {
		return nil, false, err
	}
	candidates, err = querySearchCandidates[T](ctx, tx, terms)
	return candidates, err == nil, err
}

func syncAndQuerySearchIndex[T model.Snapshot](ctx context.Context, s *Store, kind model.Kind, path string, terms []string) (candidates []T, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock, err := s.TrackingLock(ctx, "answer-search\x00"+path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()

	state, err := s.readSearchState(ctx, kind, true)
	if err != nil {
		return nil, err
	}
	db, err := openAnswerSearchDB(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()

	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return nil, err
	}
	if mode != "wal" {
		return nil, fmt.Errorf("search index journal mode is %q", mode)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA synchronous=NORMAL"); err != nil {
		return nil, err
	}

	candidates, existing, schemaReset, hit, err := inspectSearchIndex[T](ctx, db, state, terms)
	if err != nil || hit {
		return candidates, err
	}

	changed := make([]tipEntry, 0, len(state.tips))
	for id, tip := range state.tips {
		if prev, ok := existing[id]; !ok || prev.tip != tip {
			changed = append(changed, tipEntry{ref: refs.For(kind, id), tip: tip})
		}
	}
	var removed []answerSearchRow
	for id, prev := range existing {
		if _, ok := state.tips[id]; !ok {
			removed = append(removed, prev)
		}
	}

	var folded []model.Snapshot
	if len(changed) > 0 {
		if folded, err = foldAll(ctx, s, changed, fold.Fold); err != nil {
			return nil, err
		}
	}

	if err := writeAnswerSearchIndex(ctx, db, state, schemaReset, existing, removed, changed, folded); err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return querySearchCandidates[T](ctx, tx, terms)
}

func readAnswerSearchMeta(ctx context.Context, tx *sql.Tx) (answerSearchMeta, bool, error) {
	var tables int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name IN ('meta', 'answers', 'answers_fts') AND type = 'table'`).Scan(&tables); err != nil || tables != 3 {
		return answerSearchMeta{}, false, err
	}
	var meta answerSearchMeta
	err := tx.QueryRowContext(ctx, `SELECT schema_version, binding, fold_generation, epoch, generation FROM meta WHERE singleton = 1`).Scan(&meta.schemaVersion, &meta.binding, &meta.foldGeneration, &meta.epoch, &meta.generation)
	if errors.Is(err, sql.ErrNoRows) {
		return answerSearchMeta{}, false, nil
	}
	return meta, err == nil, err
}

func inspectSearchIndex[T model.Snapshot](ctx context.Context, db *sql.DB, state answerSearchState, terms []string) (candidates []T, existing map[model.EntityID]answerSearchRow, schemaReset, hit bool, err error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	meta, ok, err := readAnswerSearchMeta(ctx, tx)
	if err != nil || !ok {
		return nil, nil, err == nil, false, err
	}
	if meta.matchesState(state) {
		candidates, err = querySearchCandidates[T](ctx, tx, terms)
		return candidates, nil, false, err == nil, err
	}
	if !meta.compatibleSchema(state) {
		return nil, nil, true, false, nil
	}
	existing, err = loadAnswerSearchRows(ctx, tx)
	return nil, existing, false, false, err
}

func loadAnswerSearchRows(ctx context.Context, tx *sql.Tx) (_ map[model.EntityID]answerSearchRow, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT rowid, id, tip, live FROM answers`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()

	existing := make(map[model.EntityID]answerSearchRow)
	for rows.Next() {
		var row answerSearchRow
		var id, tip string
		var live int
		if err := rows.Scan(&row.rowid, &id, &tip, &live); err != nil {
			return nil, err
		}
		row.tip, row.live = model.SHA(tip), live != 0
		existing[model.EntityID(id)] = row
	}
	return existing, rows.Err()
}

func writeAnswerSearchIndex(ctx context.Context, db *sql.DB, state answerSearchState, schemaReset bool, existing map[model.EntityID]answerSearchRow, removed []answerSearchRow, changed []tipEntry, folded []model.Snapshot) (err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			err = errors.Join(err, tx.Rollback())
		}
	}()

	if schemaReset {
		for _, stmt := range answerSearchSchemaDDL {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
	}
	if len(removed) > 0 || len(changed) > 0 {
		if err := applyAnswerSearchUpdates(ctx, tx, existing, removed, changed, folded); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, queryAnswerSearchUpsertMeta, answerSearchSchemaVersion, state.binding, foldCacheGeneration, state.epoch, strconv.FormatUint(state.generation, 10)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func applyAnswerSearchUpdates(ctx context.Context, tx *sql.Tx, existing map[model.EntityID]answerSearchRow, removed []answerSearchRow, changed []tipEntry, folded []model.Snapshot) (err error) {
	deleteFTS, err := tx.PrepareContext(ctx, `DELETE FROM answers_fts WHERE rowid = ?`)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, deleteFTS.Close()) }()

	deleteAnswer, err := tx.PrepareContext(ctx, `DELETE FROM answers WHERE rowid = ?`)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, deleteAnswer.Close()) }()

	deleteRow := func(prev answerSearchRow) error {
		if prev.live {
			if _, err := deleteFTS.ExecContext(ctx, prev.rowid); err != nil {
				return err
			}
		}
		_, err := deleteAnswer.ExecContext(ctx, prev.rowid)
		return err
	}
	for _, prev := range removed {
		if err := deleteRow(prev); err != nil {
			return err
		}
	}
	if len(changed) == 0 {
		return nil
	}

	insertAnswer, err := tx.PrepareContext(ctx, `INSERT INTO answers(id, tip, live, folded, skipped_ops) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, insertAnswer.Close()) }()

	insertFTS, err := tx.PrepareContext(ctx, `INSERT INTO answers_fts(rowid, title, tags, body, retrieval_text) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, insertFTS.Close()) }()

	for i, snap := range folded {
		id := snap.EntityID()
		if prev, ok := existing[id]; ok {
			if err := deleteRow(prev); err != nil {
				return err
			}
		}
		tip := string(changed[i].tip)
		if !searchableLive(snap) {
			if _, err := insertAnswer.ExecContext(ctx, string(id), tip, 0, nil, 0); err != nil {
				return err
			}
			continue
		}
		encoded, ok := encodeFoldEntry(snap, 0, 0)
		if !ok {
			return fmt.Errorf("encode folded %s %s", snap.Meta().Kind, id)
		}
		res, err := insertAnswer.ExecContext(ctx, string(id), tip, 1, encoded, snap.Meta().SkippedOps)
		if err != nil {
			return err
		}
		rowid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		title, tags, body, extra := searchFields(snap)
		if _, err := insertFTS.ExecContext(ctx, rowid, title, tags, body, extra); err != nil {
			return err
		}
	}
	return nil
}

func querySearchCandidates[T model.Snapshot](ctx context.Context, tx *sql.Tx, terms []string) ([]T, error) {
	for _, term := range terms {
		if term == "" {
			rows, err := tx.QueryContext(ctx, queryAnswerSearchAll)
			if err != nil {
				return nil, err
			}
			return scanSearchRows[T](rows, make(map[int64]struct{}), nil)
		}
	}
	seenTerms := make(map[string]struct{}, len(terms))
	seenRows := make(map[int64]struct{})
	var out []T
	for _, raw := range terms {
		term := strings.ToLower(raw)
		useFTS := useAnswerSearchFTS(term)
		queryTerm := term
		if useFTS {
			queryTerm = answerSearchFTSTerm(term)
		}
		if _, dup := seenTerms[queryTerm]; dup {
			continue
		}
		seenTerms[queryTerm] = struct{}{}
		var rows *sql.Rows
		var err error
		if useFTS {
			rows, err = tx.QueryContext(ctx, queryAnswerSearchFTS, fts5Phrase(queryTerm))
		} else {
			rows, err = tx.QueryContext(ctx, queryAnswerSearchScan, queryTerm, queryTerm, queryTerm, queryTerm)
		}
		if err != nil {
			return nil, err
		}
		if out, err = scanSearchRows(rows, seenRows, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func scanSearchRows[T model.Snapshot](rows *sql.Rows, seen map[int64]struct{}, out []T) (_ []T, err error) {
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var rowid int64
		var folded []byte
		var skippedOps int
		if err := rows.Scan(&rowid, &folded, &skippedOps); err != nil {
			return nil, err
		}
		if _, dup := seen[rowid]; dup {
			continue
		}
		seen[rowid] = struct{}{}
		cand, err := decodeSearchCandidate[T](folded, skippedOps)
		if err != nil {
			return nil, err
		}
		if searchableLive(cand) {
			out = append(out, cand)
		}
	}
	return out, rows.Err()
}

func decodeSearchCandidate[T model.Snapshot](folded []byte, skippedOps int) (T, error) {
	var zero T
	snap, _, _, ok := decodeFoldEntry(folded)
	if !ok {
		return zero, errors.New("search index holds an invalid folded entry")
	}
	typed, ok := withSkippedOps(snap, skippedOps).(T)
	if !ok {
		return zero, fmt.Errorf("search index holds unexpected snapshot %T", snap)
	}
	return typed, nil
}

func searchFields(snap model.Snapshot) (title, tags, body, extra string) {
	switch v := snap.(type) {
	case model.Note:
		return strings.ToLower(v.Title), lowerJoined(v.Tags), strings.ToLower(v.Body), ""
	case model.Doc:
		return strings.ToLower(v.Title), lowerJoined(v.Tags), strings.ToLower(v.Body), strings.ToLower(v.When)
	case model.Task:
		return strings.ToLower(v.Title), lowerJoined(v.Labels), strings.ToLower(v.Description), ""
	case model.Log:
		texts := make([]string, len(v.Entries))
		for i, e := range v.Entries {
			texts[i] = e.Text
		}
		return strings.ToLower(v.Title), lowerJoined(v.Tags), lowerJoined(texts), ""
	case model.Runbook:
		steps := make([]string, len(v.Steps))
		for i, st := range v.Steps {
			steps[i] = st.Text
		}
		return strings.ToLower(v.Title), lowerJoined(v.Labels), strings.ToLower(v.Description), lowerJoined(steps)
	case model.Investigation:
		more := make([]string, 0, len(v.Entries)+len(v.Findings))
		for _, e := range v.Entries {
			more = append(more, e.Text)
		}
		for _, f := range v.Findings {
			more = append(more, f.Text)
		}
		return strings.ToLower(v.Title), lowerJoined(v.Tags), lowerJoined([]string{v.Premise, v.Body, v.RootCause}), lowerJoined(more)
	case model.Plan:
		return strings.ToLower(v.Title), lowerJoined(v.Labels), strings.ToLower(v.Body), strings.ToLower(v.Outcome)
	case model.Answer:
		return strings.ToLower(v.Title), lowerJoined(v.Tags), strings.ToLower(v.Body), strings.ToLower(v.RetrievalText)
	default:
		panic(fmt.Sprintf("unsupported searchable snapshot %T", snap))
	}
}

func withSkippedOps(snap model.Snapshot, skippedOps int) model.Snapshot {
	if skippedOps == 0 {
		return snap
	}
	switch v := snap.(type) {
	case model.Note:
		v.SkippedOps = skippedOps
		return v
	case model.Doc:
		v.SkippedOps = skippedOps
		return v
	case model.Task:
		v.SkippedOps = skippedOps
		return v
	case model.Log:
		v.SkippedOps = skippedOps
		return v
	case model.Runbook:
		v.SkippedOps = skippedOps
		return v
	case model.Investigation:
		v.SkippedOps = skippedOps
		return v
	case model.Plan:
		v.SkippedOps = skippedOps
		return v
	case model.Answer:
		v.SkippedOps = skippedOps
		return v
	default:
		return snap
	}
}

func useAnswerSearchFTS(term string) bool {
	return utf8.RuneCountInString(term) >= 3 && !strings.ContainsRune(term, 0) && utf8.ValidString(term)
}

func answerSearchFTSTerm(term string) string {
	runes := 0
	for i := range term {
		if runes == answerSearchMaxFTSRunes {
			return term[:i]
		}
		runes++
	}
	return term
}

func fts5Phrase(term string) string {
	return `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
}

func lowerJoined(items []string) string {
	if len(items) == 0 {
		return ""
	}
	lowered := make([]string, len(items))
	for i, item := range items {
		lowered[i] = strings.ToLower(item)
	}
	return strings.Join(lowered, "\n")
}
