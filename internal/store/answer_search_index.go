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
	"github.com/yasyf/cc-notes/internal/managed"
	"github.com/yasyf/cc-notes/internal/refs"
	"github.com/yasyf/cc-notes/model"
)

const (
	answerSearchIndexSubdir   = "cc-notes"
	answerSearchIndexName     = "answer-search-v1.sqlite"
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
	return m.schemaVersion == answerSearchSchemaVersion &&
		m.binding == state.binding &&
		m.foldGeneration == foldCacheGeneration
}

func (m answerSearchMeta) matchesState(state answerSearchState) bool {
	return m.compatibleSchema(state) &&
		m.epoch == state.epoch &&
		m.generation == strconv.FormatUint(state.generation, 10)
}

type answerSearchRow struct {
	rowid int64
	tip   model.SHA
	live  bool
}

func (s *Store) answerSearchIndexPath() string {
	return filepath.Join(s.recordsCommonDir, answerSearchIndexSubdir, answerSearchIndexName)
}

// SearchAnswerCandidates returns live answers matching at least one term in
// terms, served from a per-store SQLite FTS5 trigram index synced lazily
// against the authority's answer generation.
func (s *Store) SearchAnswerCandidates(ctx context.Context, terms []string) ([]model.Answer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.pins != nil {
		return s.ListAnswers(ctx, false, false)
	}
	fromRefs, err := s.tipsFromRefs()
	if err != nil {
		return nil, err
	}
	if fromRefs {
		return s.ListAnswers(ctx, false, false)
	}
	if err := s.CheckRecords(); err != nil {
		return nil, err
	}
	if len(terms) == 0 {
		return nil, nil
	}
	state, err := s.readAnswerSearchState(ctx, false)
	if err != nil {
		return nil, err
	}
	path, err := filepath.Abs(s.answerSearchIndexPath())
	if err != nil {
		return nil, err
	}
	candidates, hit, err := tryQueryAnswerSearchIndex(ctx, path, state, terms)
	if err != nil {
		return nil, err
	}
	if hit {
		return candidates, nil
	}
	return s.syncAndQueryAnswerSearchIndex(ctx, path, terms)
}

func (s *Store) readAnswerSearchState(ctx context.Context, withTips bool) (answerSearchState, error) {
	source, err := queryMetadataIdentity(ctx, s, model.KindAnswer)
	if err != nil {
		return answerSearchState{}, err
	}
	for {
		var state answerSearchState
		hit := false
		needSync := false
		needRebuild := false
		run := func(tx *bolt.Tx, writable bool) error {
			if queryMetadataBinding(tx, source.binding) != nil {
				if err := validateQueryMetadataBinding(tx, source); err != nil {
					return err
				}
			}
			syncState, err := source.answerSourceState(tx)
			if err != nil {
				return err
			}
			switch syncState {
			case answerSourceMissingBinding:
				needRebuild = true
				return nil
			case answerSourceStale:
				if !writable {
					needSync = true
					return nil
				}
				if err := source.synchronizeSource(ctx, tx); err != nil {
					return err
				}
			}
			if err := validateQueryMetadataBinding(tx, source); err != nil {
				return err
			}
			bucket := queryMetadataBinding(tx, source.binding)
			if bucket == nil {
				state = answerSearchState{binding: source.binding}
				hit = true
				return nil
			}
			genBucket := queryGenerationBinding(tx, source.binding)
			if genBucket == nil {
				return managed.ErrReindex
			}
			current, err := readQueryGeneration(genBucket, queryCurrentRoot)
			if err != nil {
				return err
			}
			epoch, _, _, _ := readAnswerFeedHeader(bucket)
			state = answerSearchState{
				binding:    source.binding,
				epoch:      epoch,
				generation: current.Number,
			}
			if withTips {
				tipsBucket := queryMetadataKindTips(tx, source.binding, model.KindAnswer)
				if tipsBucket != nil {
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
						return err
					}
					state.tips = tips
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			hit = true
			return nil
		}
		err = s.managedView(ctx, func(tx *bolt.Tx) error { return run(tx, false) })
		if err == nil && needRebuild {
			var rebuilt bool
			rebuilt, err = source.rebuildMissingBinding(ctx)
			if err == nil && rebuilt {
				continue
			}
		}
		if err == nil && needSync {
			err = s.withManagedExclusive(ctx, func(db *bolt.DB) error {
				return db.Update(func(tx *bolt.Tx) error { return run(tx, true) })
			})
			if err == nil && needRebuild {
				var rebuilt bool
				rebuilt, err = source.rebuildMissingBinding(ctx)
				if err == nil && rebuilt {
					continue
				}
			}
		}
		if err != nil {
			return answerSearchState{}, err
		}
		if !hit {
			return answerSearchState{}, errors.New("answer search authority metadata is unavailable or inconsistent")
		}
		return state, nil
	}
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

func tryQueryAnswerSearchIndex(ctx context.Context, path string, state answerSearchState, terms []string) (candidates []model.Answer, hit bool, err error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if info.Size() == 0 {
		return nil, false, nil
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
	candidates, err = queryAnswerSearchCandidates(ctx, tx, terms)
	if err != nil {
		return nil, false, err
	}
	return candidates, true, nil
}

func (s *Store) syncAndQueryAnswerSearchIndex(ctx context.Context, path string, terms []string) (candidates []model.Answer, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	lock, err := s.TrackingLock(ctx, "answer-search\x00"+path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()

	state, err := s.readAnswerSearchState(ctx, true)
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
		return nil, fmt.Errorf("answer search index journal mode is %q", mode)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA synchronous=NORMAL"); err != nil {
		return nil, err
	}

	candidates, existing, schemaReset, hit, err := inspectAnswerSearchIndex(ctx, db, state, terms)
	if err != nil {
		return nil, err
	}
	if hit {
		return candidates, nil
	}

	changed := make([]tipEntry, 0, len(state.tips))
	for id, tip := range state.tips {
		if prev, ok := existing[id]; !ok || prev.tip != tip {
			changed = append(changed, tipEntry{ref: refs.For(model.KindAnswer, id), tip: tip})
		}
	}
	var removed []answerSearchRow
	for id, prev := range existing {
		if _, ok := state.tips[id]; !ok {
			removed = append(removed, prev)
		}
	}

	var foldedAnswers []model.Answer
	if len(changed) > 0 {
		foldedAnswers, err = foldAll(ctx, s, changed, fold.Answer)
		if err != nil {
			return nil, err
		}
	}

	if err := writeAnswerSearchIndex(ctx, db, state, schemaReset, existing, removed, changed, foldedAnswers); err != nil {
		return nil, err
	}
	return queryAnswerSearchIndex(ctx, db, terms)
}

func readAnswerSearchMeta(ctx context.Context, tx *sql.Tx) (answerSearchMeta, bool, error) {
	var tables int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name IN ('meta', 'answers', 'answers_fts') AND type = 'table'`).Scan(&tables); err != nil {
		return answerSearchMeta{}, false, err
	}
	if tables != 3 {
		return answerSearchMeta{}, false, nil
	}
	var meta answerSearchMeta
	err := tx.QueryRowContext(ctx, `SELECT schema_version, binding, fold_generation, epoch, generation FROM meta WHERE singleton = 1`).Scan(
		&meta.schemaVersion,
		&meta.binding,
		&meta.foldGeneration,
		&meta.epoch,
		&meta.generation,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return answerSearchMeta{}, false, nil
	}
	if err != nil {
		return answerSearchMeta{}, false, err
	}
	return meta, true, nil
}

func inspectAnswerSearchIndex(ctx context.Context, db *sql.DB, state answerSearchState, terms []string) (candidates []model.Answer, existing map[model.EntityID]answerSearchRow, schemaReset, hit bool, err error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	meta, ok, err := readAnswerSearchMeta(ctx, tx)
	if err != nil {
		return nil, nil, false, false, err
	}
	if !ok {
		return nil, nil, true, false, nil
	}
	if meta.matchesState(state) {
		candidates, err = queryAnswerSearchCandidates(ctx, tx, terms)
		if err != nil {
			return nil, nil, false, false, err
		}
		return candidates, nil, false, true, nil
	}
	if !meta.compatibleSchema(state) {
		return nil, nil, true, false, nil
	}
	existing, err = loadAnswerSearchRows(ctx, tx)
	if err != nil {
		return nil, nil, false, false, err
	}
	return nil, existing, false, false, nil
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
		var id string
		var tip string
		var live int
		if err := rows.Scan(&row.rowid, &id, &tip, &live); err != nil {
			return nil, err
		}
		row.tip = model.SHA(tip)
		row.live = live != 0
		existing[model.EntityID(id)] = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return existing, nil
}

func writeAnswerSearchIndex(ctx context.Context, db *sql.DB, state answerSearchState, schemaReset bool, existing map[model.EntityID]answerSearchRow, removed []answerSearchRow, changed []tipEntry, foldedAnswers []model.Answer) (err error) {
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
		if err := applyAnswerSearchUpdates(ctx, tx, existing, removed, changed, foldedAnswers); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, queryAnswerSearchUpsertMeta,
		answerSearchSchemaVersion,
		state.binding,
		foldCacheGeneration,
		state.epoch,
		strconv.FormatUint(state.generation, 10),
	); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func applyAnswerSearchUpdates(ctx context.Context, tx *sql.Tx, existing map[model.EntityID]answerSearchRow, removed []answerSearchRow, changed []tipEntry, foldedAnswers []model.Answer) (err error) {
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

	for _, prev := range removed {
		if prev.live {
			if _, err := deleteFTS.ExecContext(ctx, prev.rowid); err != nil {
				return err
			}
		}
		if _, err := deleteAnswer.ExecContext(ctx, prev.rowid); err != nil {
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

	for i, ans := range foldedAnswers {
		if prev, ok := existing[ans.ID]; ok {
			if prev.live {
				if _, err := deleteFTS.ExecContext(ctx, prev.rowid); err != nil {
					return err
				}
			}
			if _, err := deleteAnswer.ExecContext(ctx, prev.rowid); err != nil {
				return err
			}
		}
		tip := string(changed[i].tip)
		if !keepInList(ans.Meta(), ListOpts{}) {
			if _, err := insertAnswer.ExecContext(ctx, string(ans.ID), tip, 0, nil, 0); err != nil {
				return err
			}
			continue
		}
		encoded, ok := encodeFoldEntry(ans, 0, 0)
		if !ok {
			return fmt.Errorf("encode folded answer %s", ans.ID)
		}
		res, err := insertAnswer.ExecContext(ctx, string(ans.ID), tip, 1, encoded, ans.SkippedOps)
		if err != nil {
			return err
		}
		rowid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := insertFTS.ExecContext(
			ctx,
			rowid,
			strings.ToLower(ans.Title),
			lowerAnswerTags(ans.Tags),
			strings.ToLower(ans.Body),
			strings.ToLower(ans.RetrievalText),
		); err != nil {
			return err
		}
	}
	return nil
}

func queryAnswerSearchIndex(ctx context.Context, db *sql.DB, terms []string) ([]model.Answer, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	return queryAnswerSearchCandidates(ctx, tx, terms)
}

func queryAnswerSearchCandidates(ctx context.Context, tx *sql.Tx, terms []string) ([]model.Answer, error) {
	for _, term := range terms {
		if term == "" {
			rows, err := tx.QueryContext(ctx, queryAnswerSearchAll)
			if err != nil {
				return nil, err
			}
			return scanAnswerSearchRows(rows, make(map[int64]struct{}), nil)
		}
	}
	seenTerms := make(map[string]struct{}, len(terms))
	seenRows := make(map[int64]struct{})
	var out []model.Answer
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
		out, err = scanAnswerSearchRows(rows, seenRows, out)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func scanAnswerSearchRows(rows *sql.Rows, seen map[int64]struct{}, out []model.Answer) (_ []model.Answer, err error) {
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
		ans, err := decodeAnswerSearchCandidate(folded, skippedOps)
		if err != nil {
			return nil, err
		}
		if keepInList(ans.Meta(), ListOpts{}) {
			out = append(out, ans)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func decodeAnswerSearchCandidate(folded []byte, skippedOps int) (model.Answer, error) {
	snap, _, _, ok := decodeFoldEntry(folded)
	if !ok {
		return model.Answer{}, errors.New("answer search index holds an invalid folded entry")
	}
	ans, ok := snap.(model.Answer)
	if !ok {
		return model.Answer{}, errors.New("answer search index holds a non-answer snapshot")
	}
	ans.SkippedOps = skippedOps
	return ans, nil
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

func lowerAnswerTags(tags []string) string {
	if len(tags) == 0 {
		return ""
	}
	lowered := make([]string, len(tags))
	for i, tag := range tags {
		lowered[i] = strings.ToLower(tag)
	}
	return strings.Join(lowered, "\n")
}
