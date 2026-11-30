/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package classifier

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" database/sql driver

	"go.bison9.com/agency/classifier/classifierfs"
)

// Item statuses in the processed table (design 7.1a).
const (
	StatusClassified   = "classified" // the model answered; the action has not run yet
	StatusActed        = "acted"      // done: the action succeeded, or the category has none
	StatusFailed       = "failed"     // fetch, model or action failed; taken again next run, up to limits.max_attempts counted attempts
	StatusUnclassified = "unclassified"
)

// Outcomes of an item handled, in the activity log and Decision.
const (
	OutcomeActed        = "acted"        // the action ran and succeeded
	OutcomeRecorded     = "recorded"     // classified; no action (none for the category, or a dry run)
	OutcomeUnclassified = "unclassified" // the reply named no category twice
	OutcomeFailed       = "failed"       // fetch, model, substitution or action failed
	// OutcomeRunFailed is a run that failed outright (run status error, not
	// a model cooldown): an activity row with no item, its error, and how
	// often the same error repeated (ActivityEntry.Count, LastAt).
	OutcomeRunFailed = "run_failed"
)

// ActivityOutcomes are the outcomes an activity row can have, the values of
// ActivityQuery.Outcome.
var ActivityOutcomes = []string{OutcomeActed, OutcomeRecorded, OutcomeUnclassified, OutcomeFailed, OutcomeRunFailed}

// Decision is one item handled: the category and reason the model gave, the
// model, the action tool (and, when it did not run, its arguments) and how
// it ended.
type Decision struct {
	ItemID   string `json:"item_id,omitempty"` // "" on a run_failed row
	Category string `json:"category,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Model    string `json:"model,omitempty"`
	Action   string `json:"action,omitempty"`
	// ActionArgs is the action's arguments after substitution, as compact
	// JSON cut to ActivityValueMax characters: set in a dry run and by
	// classifier_test (no action runs there), and when the action failed.
	ActionArgs string `json:"action_args,omitempty"`
	// Replies are the model's replies to an item left unclassified, the
	// first and the retry's, each cut to ActivityValueMax characters.
	Replies []string `json:"replies,omitempty"`
	// Rules are, for a decision with a category, always set: the labels of
	// the rules the model cited for its answer (rules.go), known labels
	// only, in its order; [RulesNone] when it said no rule applied; empty
	// when it gave no Rules line or cited only unknown labels. A decision
	// without a category has none (nil, left out). UnknownRules counts the
	// cited labels that matched no rule loaded for the request.
	Rules        []string `json:"rules,omitzero"`
	UnknownRules int      `json:"unknown_rules,omitempty"`
	// UnknownLabels are those cited labels as the model wrote them (each
	// once; rules.go says how many and how long), so the agent can see what
	// the model takes its rules to be called. Decisions stored before they
	// were kept have a count and no labels.
	UnknownLabels []string `json:"unknown_labels,omitempty"`
	// MissingFields are the fetch fields whose path is not in the fetch
	// result (dotpath.Absent; a field that is there but empty is in the
	// fields as "", not here); ShortenedFields are the fields cut to fit the
	// item's budget (fetch.max_chars).
	MissingFields   []string  `json:"missing_fields,omitempty"`
	ShortenedFields []string  `json:"shortened_fields,omitempty"`
	Outcome         string    `json:"outcome"`
	Error           string    `json:"error,omitempty"`
	DryRun          bool      `json:"dry_run,omitempty"`
	Rerun           bool      `json:"rerun,omitempty"`
	At              time.Time `json:"at"`
}

// ActivityEntry is one activity log row: a Decision and the fields sent to
// the model, each value cut to ActivityValueMax characters. A run_failed row
// has no item: At is the first failure, Count the failed runs with the same
// error in a row and LastAt the latest of them.
type ActivityEntry struct {
	Decision
	Fields map[string]string `json:"fields,omitempty"`
	Count  int               `json:"count,omitempty"`
	LastAt time.Time         `json:"last_at,omitzero"`
	// Detail is, on a run_failed row of a run stopped by
	// stop_after_failures, the full error of the latest such run's last
	// item (its error is the stable cause).
	Detail string `json:"detail,omitempty"`
}

// RunRecord is a classifier's last run.
type RunRecord struct {
	StartedAt    time.Time `json:"started_at"`
	EndedAt      time.Time `json:"ended_at"`
	Status       string    `json:"status"` // RunOK, RunError or RunStopped
	Error        string    `json:"error,omitempty"`
	Listed       int       `json:"listed"`
	NewItems     int       `json:"new_items"`
	Classified   int       `json:"classified"`
	Acted        int       `json:"acted"`
	Unclassified int       `json:"unclassified"`
	Failed       int       `json:"failed"`
	DryRun       bool      `json:"dry_run,omitempty"`
	// Pages is the calls of the source tool that listed items; Listing how
	// the listing ended (ListComplete, ListEnough or ListMaxPages), "" for a
	// source without paging. MoreItems: items to handle were left for the
	// next run (more than items_per_run were found, or the listing stopped
	// once it had that many).
	Pages     int    `json:"pages,omitempty"`
	Listing   string `json:"listing,omitempty"`
	MoreItems bool   `json:"more_items,omitempty"`
	// cause is what a failed run is down to (not stored): the advice of
	// the agent's notice.
	cause cause
	// lastItemError is the full error of the last item of a run stopped by
	// stop_after_failures: the run_failed row's detail, not its fold key.
	lastItemError string
}

// Run statuses.
const (
	RunOK      = "ok"
	RunError   = "error"   // the run could not list its items, its listing ended at the page maximum, its model could not be used, or stop_after_failures items failed in a row
	RunStopped = "stopped" // the classifier was stopped, or the service stopped, mid-run
)

// ActivityQuery selects activity entries: newest first, Limit (default
// DefaultActivityLimit, at most MaxActivityLimit) after Offset, optionally
// only those with Outcome (one of ActivityOutcomes) and those whose fields,
// item id, category, reason, action arguments, error or unknown cited labels contain Search
// (case-insensitive).
type ActivityQuery struct {
	Limit   int
	Offset  int
	Search  string
	Outcome string
	// Rule, when set, keeps only the entries that cite it: a rule's label
	// in any accepted form (rules.go), or RulesNone for those that cited
	// no rule. Activity refuses a label it cannot match.
	Rule string
	// rule is Rule resolved to the label stored in the log.
	rule string
	// itemsOnly leaves out run_failed rows (Status's recent decisions).
	itemsOnly bool
}

// Activity query limits.
const (
	DefaultActivityLimit = 20
	MaxActivityLimit     = 200
)

const stateSchema = `
CREATE TABLE IF NOT EXISTS processed (
  classifier TEXT NOT NULL, item_id TEXT NOT NULL,
  status TEXT NOT NULL,
  category TEXT, reason TEXT, model TEXT,
  classified_at INTEGER, acted_at INTEGER, attempts INTEGER NOT NULL DEFAULT 0,
  error TEXT, updated_at INTEGER NOT NULL, last_seen INTEGER NOT NULL, rules TEXT, unknown_rules INTEGER,
  unknown_labels TEXT,
  PRIMARY KEY (classifier, item_id));
CREATE TABLE IF NOT EXISTS dry_run (
  classifier TEXT NOT NULL, item_id TEXT NOT NULL, category TEXT, reason TEXT, model TEXT,
  decided_at INTEGER NOT NULL, last_seen INTEGER NOT NULL, PRIMARY KEY (classifier, item_id));
CREATE TABLE IF NOT EXISTS dry_failed (
  classifier TEXT NOT NULL, item_id TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, error TEXT,
  updated_at INTEGER NOT NULL, last_seen INTEGER NOT NULL, PRIMARY KEY (classifier, item_id));
` + activityTable + `;
CREATE INDEX IF NOT EXISTS activity_by_time ON activity (classifier, at DESC);
CREATE TABLE IF NOT EXISTS runs (
  classifier TEXT PRIMARY KEY, started_at INTEGER, ended_at INTEGER, status TEXT, error TEXT,
  listed INTEGER, new_items INTEGER, classified INTEGER, acted INTEGER, unclassified INTEGER, failed INTEGER, dry_run INTEGER);
CREATE TABLE IF NOT EXISTS run_failures (
  classifier TEXT PRIMARY KEY, failures INTEGER NOT NULL DEFAULT 0, muted_until INTEGER, open_row INTEGER);
CREATE TABLE IF NOT EXISTS invalid_reports (classifier TEXT PRIMARY KEY, hash TEXT NOT NULL);
`

// activityTable creates the activity table. A run_failed row has no item_id
// (NULL) and has count and last_at. replies, missing_fields and
// shortened_fields are JSON lists of strings, NULL when empty; so is rules,
// the cited labels (Decision.Rules, read back as an empty list for a row
// with a category), with unknown_rules their count of unknown labels (NULL
// when none).
const activityTable = `CREATE TABLE IF NOT EXISTS activity (
  id INTEGER PRIMARY KEY, classifier TEXT NOT NULL, at INTEGER NOT NULL, item_id TEXT,
  fields TEXT NOT NULL,
  category TEXT, reason TEXT, model TEXT, action TEXT, outcome TEXT NOT NULL, error TEXT,
  dry_run INTEGER NOT NULL, rerun INTEGER NOT NULL, action_args TEXT, count INTEGER, last_at INTEGER,
  replies TEXT, missing_fields TEXT, shortened_fields TEXT, detail TEXT, rules TEXT, unknown_rules INTEGER,
  unknown_labels TEXT)`

// addedActivityColumns are the activity columns added after the table
// first shipped, with their types, added to a state.db written before they
// existed.
var addedActivityColumns = []struct{ name, typ string }{
	{"action_args", "TEXT"},
	{"replies", "TEXT"},
	{"missing_fields", "TEXT"},
	{"shortened_fields", "TEXT"},
	{"detail", "TEXT"},
	{"rules", "TEXT"},
	{"unknown_rules", "INTEGER"},
	{"unknown_labels", "TEXT"},
}

// addedProcessedColumns are the processed columns added after the table
// first shipped: the citation of the stored answer (rules as a JSON list),
// reused with it.
var addedProcessedColumns = []struct{ name, typ string }{{"rules", "TEXT"}, {"unknown_rules", "INTEGER"}, {"unknown_labels", "TEXT"}}

// addedRunColumns are the runs columns added after the table first shipped:
// how the run's listing went (RunRecord.Pages, Listing, MoreItems).
var addedRunColumns = []struct{ name, typ string }{{"pages", "INTEGER"}, {"listing", "TEXT"}, {"more_items", "INTEGER"}}

// stateDB is one folder's state.db.
type stateDB struct {
	db   *sql.DB
	path string
}

// stateDSN is the driver DSN (the audit store's flags): WAL, a busy timeout
// so parallel item writes wait for each other, NORMAL sync. readOnly opens it
// without writing (Inspect).
func stateDSN(path string, readOnly bool) string {
	q := []string{"_pragma=busy_timeout(5000)", "_pragma=journal_mode(WAL)", "_pragma=synchronous(NORMAL)"}
	if readOnly {
		q = []string{"mode=ro", "_pragma=busy_timeout(5000)"}
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: strings.Join(q, "&")}
	return u.String()
}

// openState opens (creating when missing) base's state.db with exactly the
// given modes: the folder (and missing parents) dirMode, the database and
// its -wal and -shm files fileMode, set again on every open.
func openState(ctx context.Context, base string, dirMode, fileMode os.FileMode) (*stateDB, error) {
	if err := mkdirAllExact(base, dirMode); err != nil {
		return nil, fmt.Errorf("create %s: %w", base, err)
	}
	path := filepath.Join(base, classifierfs.StateFile)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, fileMode) // #nosec G304 -- <base>/state.db
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", path, err)
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	if err = os.Chmod(path, fileMode); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", stateDSN(path, false))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if _, err := db.ExecContext(ctx, stateSchema); err != nil {
		return nil, errors.Join(fmt.Errorf("schema %s: %w", path, err), db.Close())
	}
	for _, column := range addedActivityColumns {
		if err := addColumn(ctx, db, "activity", column.name, column.typ); err != nil {
			return nil, errors.Join(fmt.Errorf("schema %s: %w", path, err), db.Close())
		}
	}
	for _, column := range addedProcessedColumns {
		if err := addColumn(ctx, db, "processed", column.name, column.typ); err != nil {
			return nil, errors.Join(fmt.Errorf("schema %s: %w", path, err), db.Close())
		}
	}
	if err := migrateAttempts(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("schema %s: %w", path, err), db.Close())
	}
	for _, column := range addedRunColumns {
		if err := addColumn(ctx, db, "runs", column.name, column.typ); err != nil {
			return nil, errors.Join(fmt.Errorf("schema %s: %w", path, err), db.Close())
		}
	}
	if err := migrateActivity(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("schema %s: %w", path, err), db.Close())
	}
	for _, side := range []string{"-wal", "-shm"} {
		if err := os.Chmod(path+side, fileMode); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.Join(err, db.Close())
		}
	}
	return &stateDB{db: db, path: path}, nil
}

// addColumn adds the column table.column of type typ to a state.db created
// before the column existed. table, column and typ are fixed names, never
// input.
func addColumn(ctx context.Context, db *sql.DB, table, column, typ string) error {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column+` `+typ) // #nosec G202 -- fixed names
	return err
}

// migrateAttempts sets every processed item's attempts to 0 in a state.db
// written before attempts were limited (its runs table has no pages column
// yet): until then every failure was counted, outages included, and nothing
// read the count. It runs before that column is added, so once.
func migrateAttempts(ctx context.Context, db *sql.DB) error {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('runs') WHERE name = 'pages'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.ExecContext(ctx, `UPDATE processed SET attempts = 0 WHERE attempts <> 0`)
	return err
}

// migrateActivity rebuilds the activity table of a state.db written before
// run_failed rows existed (item_id NOT NULL, no count and last_at), keeping
// every row: SQLite cannot drop a NOT NULL constraint in place.
func migrateActivity(ctx context.Context, db *sql.DB) (err error) {
	var n int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('activity') WHERE name = 'last_at'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	const columns = `id, classifier, at, item_id, fields, category, reason, model, action, outcome, error, dry_run, rerun, action_args`
	for _, q := range []string{
		`ALTER TABLE activity RENAME TO activity_old`,
		`DROP INDEX IF EXISTS activity_by_time`,
		activityTable,
		`INSERT INTO activity (` + columns + `) SELECT ` + columns + ` FROM activity_old`,
		`DROP TABLE activity_old`,
		`CREATE INDEX activity_by_time ON activity (classifier, at DESC)`,
	} {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *stateDB) close() error { return s.db.Close() }

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMS(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64).UTC()
}

// processedRow is one item's row in the processed table.
type processedRow struct {
	status   string
	category string
	reason   string
	model    string
	attempts int
	// rules and unknownRules are the citation of the answer
	// (Decision.Rules, UnknownRules), reused with it.
	rules        []string
	unknownRules int
	// unknownLabels are the unknown labels as cited (Decision.UnknownLabels).
	unknownLabels []string
}

// processed returns every processed row of classifier cls by item id.
func (s *stateDB) processed(ctx context.Context, cls string) (_ map[string]processedRow, err error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_id, status, COALESCE(category,''), COALESCE(reason,''), COALESCE(model,''), attempts,
  COALESCE(rules,''), COALESCE(unknown_rules,0), COALESCE(unknown_labels,'') FROM processed WHERE classifier = ?`, cls)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out := map[string]processedRow{}
	for rows.Next() {
		var id string
		var r processedRow
		var rules, unknown string
		if err := rows.Scan(&id, &r.status, &r.category, &r.reason, &r.model, &r.attempts, &rules, &r.unknownRules, &unknown); err != nil {
			return nil, err
		}
		r.rules, r.unknownLabels = fromJSONList(rules), fromJSONList(unknown)
		out[id] = r
	}
	return out, rows.Err()
}

// setClassified records the model's answer for an item (its action
// pending): the decision's category, reason, model and cited rules.
func (s *stateDB) setClassified(ctx context.Context, cls, item string, d Decision, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO processed (classifier, item_id, status, category, reason, model, classified_at, acted_at, attempts, error, updated_at, last_seen,
  rules, unknown_rules, unknown_labels)
VALUES (?, ?, ?, ?, ?, ?, ?, NULL, 0, NULL, ?, ?, ?, ?, ?)
ON CONFLICT (classifier, item_id) DO UPDATE SET status = excluded.status, category = excluded.category,
  reason = excluded.reason, model = excluded.model, classified_at = excluded.classified_at,
  acted_at = NULL, error = NULL, updated_at = excluded.updated_at, rules = excluded.rules, unknown_rules = excluded.unknown_rules,
  unknown_labels = excluded.unknown_labels`,
		cls, item, StatusClassified, d.Category, d.Reason, d.Model, ms(now), ms(now), ms(now), jsonList(d.Rules), nullableInt(d.UnknownRules),
		jsonList(d.UnknownLabels))
	return err
}

// setActed marks an item done. Its row must exist (setClassified wrote it);
// anything but exactly one row changed is an error.
func (s *stateDB) setActed(ctx context.Context, cls, item string, now time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE processed SET status = ?, acted_at = ?, error = NULL, updated_at = ? WHERE classifier = ? AND item_id = ?`,
		StatusActed, ms(now), ms(now), cls, item)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("mark %s acted: %d rows changed, want 1", item, n)
	}
	return nil
}

// setFailed records a failure for an item, keeping any category it has. The
// attempt is counted apart (addAttempts), once the run knows whether the
// failure is the item's own.
func (s *stateDB) setFailed(ctx context.Context, cls, item, errText string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO processed (classifier, item_id, status, attempts, error, updated_at, last_seen) VALUES (?, ?, ?, 0, ?, ?, ?)
ON CONFLICT (classifier, item_id) DO UPDATE SET status = excluded.status,
  error = excluded.error, updated_at = excluded.updated_at`,
		cls, item, StatusFailed, errText, ms(now), ms(now))
	return err
}

// setDryFailed records a dry-run failure for an item (dry_failed: the item
// has no dry-run decision, so the next dry run tries it again).
func (s *stateDB) setDryFailed(ctx context.Context, cls, item, errText string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO dry_failed (classifier, item_id, attempts, error, updated_at, last_seen) VALUES (?, ?, 0, ?, ?, ?)
ON CONFLICT (classifier, item_id) DO UPDATE SET error = excluded.error, updated_at = excluded.updated_at`,
		cls, item, errText, ms(now), ms(now))
	return err
}

// dryFailed returns the counted attempts of cls's items whose dry run
// failed, by item id.
func (s *stateDB) dryFailed(ctx context.Context, cls string) (_ map[string]int, err error) {
	return s.countBy(ctx, `SELECT item_id, attempts FROM dry_failed WHERE classifier = ?`, cls)
}

// attemptTables are the tables that count a failing item's attempts: live
// items and dry-run ones.
const (
	tableProcessed = "processed"
	tableDryRun    = "dry_run"
	tableDryFailed = "dry_failed"
)

// addAttempts counts one attempt for each of cls's failed items ids, in
// table processed (rows still failed) or dry_failed.
func (s *stateDB) addAttempts(ctx context.Context, table, cls string, ids []string) error {
	var where string
	switch table {
	case tableProcessed:
		where = ` AND status = '` + StatusFailed + `'`
	case tableDryFailed:
	default:
		return fmt.Errorf("unknown table %s", table)
	}
	return s.inChunks(ids, func(placeholders string, chunk []any) error {
		_, err := s.db.ExecContext(ctx, `UPDATE `+table+` SET attempts = attempts + 1 WHERE classifier = ?`+where+
			` AND item_id IN (`+placeholders+`)`, append([]any{cls}, chunk...)...) // #nosec G202 -- a fixed table name and placeholders
		return err
	})
}

// resetAttempts gives every failed item of cls its attempts back, live and
// dry run: the agent changed the definition, so items given up on are tried
// again.
func (s *stateDB) resetAttempts(ctx context.Context, cls string) error {
	for _, q := range []string{
		`UPDATE processed SET attempts = 0 WHERE classifier = ? AND status = '` + StatusFailed + `'`,
		`UPDATE dry_failed SET attempts = 0 WHERE classifier = ?`,
	} {
		if _, err := s.db.ExecContext(ctx, q, cls); err != nil {
			return err
		}
	}
	return nil
}

// gaveUp is the number of cls's failed items with maxAttempts counted
// attempts or more, which runs no longer take: live and dry run.
func (s *stateDB) gaveUp(ctx context.Context, cls string, maxAttempts int) (live, dry int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM processed WHERE classifier = ? AND status = ? AND attempts >= ?`,
		cls, StatusFailed, maxAttempts).Scan(&live)
	if err != nil {
		return 0, 0, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dry_failed WHERE classifier = ? AND attempts >= ?`,
		cls, maxAttempts).Scan(&dry)
	return live, dry, err
}

// setUnclassified records that the model named no category for an item.
func (s *stateDB) setUnclassified(ctx context.Context, cls, item, model string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO processed (classifier, item_id, status, category, reason, model, classified_at, attempts, error, updated_at, last_seen)
VALUES (?, ?, ?, NULL, NULL, ?, ?, 0, NULL, ?, ?)
ON CONFLICT (classifier, item_id) DO UPDATE SET status = excluded.status, category = NULL, reason = NULL,
  model = excluded.model, classified_at = excluded.classified_at, acted_at = NULL, error = NULL, updated_at = excluded.updated_at`,
		cls, item, StatusUnclassified, model, ms(now), ms(now), ms(now))
	return err
}

// dryDecided returns the item ids of cls that have a dry-run decision.
func (s *stateDB) dryDecided(ctx context.Context, cls string) (_ map[string]bool, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT item_id FROM dry_run WHERE classifier = ?`, cls)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// setDry records a dry-run decision, which ends any failure recorded for
// the item's dry run.
func (s *stateDB) setDry(ctx context.Context, cls, item, category, reason, model string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO dry_run (classifier, item_id, category, reason, model, decided_at, last_seen) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (classifier, item_id) DO UPDATE SET category = excluded.category, reason = excluded.reason,
  model = excluded.model, decided_at = excluded.decided_at`,
		cls, item, category, reason, model, ms(now), ms(now))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM dry_failed WHERE classifier = ? AND item_id = ?`, cls, item)
	return err
}

// markSeen sets last_seen to now for every id of cls that the source lists
// now, in table processed, dry_run or dry_failed, so an item is kept while
// it stays listed (design 7.1c: retention runs from when it leaves).
func (s *stateDB) markSeen(ctx context.Context, table, cls string, ids []string, now time.Time) error {
	if table != tableProcessed && table != tableDryRun && table != tableDryFailed {
		return fmt.Errorf("unknown table %s", table)
	}
	return s.inChunks(ids, func(placeholders string, chunk []any) error {
		_, err := s.db.ExecContext(ctx, `UPDATE `+table+` SET last_seen = ? WHERE classifier = ? AND item_id IN (`+placeholders+`)`,
			append([]any{ms(now), cls}, chunk...)...) // #nosec G202 -- a fixed table name and placeholders
		return err
	})
}

// inChunks calls fn for ids in chunks of at most idChunk, with the chunk's
// "?,?,..." placeholders and its ids as arguments.
func (s *stateDB) inChunks(ids []string, fn func(placeholders string, chunk []any) error) error {
	for len(ids) > 0 {
		n := min(len(ids), idChunk)
		chunk := make([]any, n)
		for i, id := range ids[:n] {
			chunk[i] = id
		}
		ids = ids[n:]
		if err := fn(strings.TrimSuffix(strings.Repeat("?,", n), ","), chunk); err != nil {
			return err
		}
	}
	return nil
}

// idChunk keeps one statement under SQLite's limit on parameters; a list of
// up to this many ids is handled in one statement.
const idChunk = 10000

// addActivity appends an activity entry; each field value is cut to
// ActivityValueMax characters.
func (s *stateDB) addActivity(ctx context.Context, cls string, e ActivityEntry) error {
	fields := make(map[string]string, len(e.Fields))
	for k, v := range e.Fields {
		fields[k] = cutRunes(v, ActivityValueMax)
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	replies := make([]string, len(e.Replies))
	for i, r := range e.Replies {
		replies[i] = cutRunes(r, ActivityValueMax)
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO activity (classifier, at, item_id, fields, category, reason, model, action, action_args, outcome, error, dry_run, rerun,
  replies, missing_fields, shortened_fields, rules, unknown_rules, unknown_labels)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		cls, ms(e.At), e.ItemID, string(data), nullable(e.Category), nullable(e.Reason), nullable(e.Model),
		nullable(e.Action), nullable(cutRunes(e.ActionArgs, ActivityValueMax)), e.Outcome, nullable(e.Error), e.DryRun, e.Rerun,
		jsonList(replies), jsonList(e.MissingFields), jsonList(e.ShortenedFields), jsonList(e.Rules), nullableInt(e.UnknownRules),
		jsonList(e.UnknownLabels))
	return err
}

// nullableInt is n for a column, NULL when 0.
func nullableInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// jsonList is list as a JSON array for a column, NULL when empty.
func jsonList(list []string) any {
	if len(list) == 0 {
		return nil
	}
	data, err := json.Marshal(list)
	if err != nil {
		return nil // a []string always marshals
	}
	return string(data)
}

// fromJSONList reads a column written by jsonList; "" or an unreadable
// value is nil.
func fromJSONList(s string) []string {
	if s == "" {
		return nil
	}
	var list []string
	if json.Unmarshal([]byte(s), &list) != nil {
		return nil
	}
	return list
}

// activity returns cls's activity entries for q, newest first.
func (s *stateDB) activity(ctx context.Context, cls string, q ActivityQuery) (_ []ActivityEntry, err error) {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultActivityLimit
	}
	limit = min(limit, MaxActivityLimit)
	offset := max(q.Offset, 0)
	query := `SELECT at, COALESCE(item_id,''), fields, COALESCE(category,''), COALESCE(reason,''), COALESCE(model,''),
  COALESCE(action,''), COALESCE(action_args,''), outcome, COALESCE(error,''), dry_run, rerun,
  COALESCE(count,0), last_at, COALESCE(replies,''), COALESCE(missing_fields,''), COALESCE(shortened_fields,''),
  COALESCE(detail,''), COALESCE(rules,''), COALESCE(unknown_rules,0), COALESCE(unknown_labels,'')
  FROM activity WHERE classifier = ?`
	args := []any{cls}
	if q.Outcome != "" {
		query += ` AND outcome = ?`
		args = append(args, q.Outcome)
	}
	if q.rule != "" {
		query += ` AND EXISTS (SELECT 1 FROM json_each(activity.rules) WHERE json_each.value = ?)`
		args = append(args, q.rule)
	}
	if q.itemsOnly {
		query += ` AND outcome <> ?`
		args = append(args, OutcomeRunFailed)
	}
	if search := strings.TrimSpace(q.Search); search != "" {
		pattern := "%" + likeEscaper.Replace(strings.ToLower(search)) + "%"
		query += ` AND (LOWER(fields) LIKE ? ESCAPE '\' OR LOWER(COALESCE(item_id,'')) LIKE ? ESCAPE '\'
  OR LOWER(COALESCE(category,'')) LIKE ? ESCAPE '\' OR LOWER(COALESCE(reason,'')) LIKE ? ESCAPE '\'
  OR LOWER(COALESCE(action_args,'')) LIKE ? ESCAPE '\' OR LOWER(COALESCE(error,'')) LIKE ? ESCAPE '\'
  OR LOWER(COALESCE(unknown_labels,'')) LIKE ? ESCAPE '\')`
		args = append(args, pattern, pattern, pattern, pattern, pattern, pattern, pattern)
	}
	query += ` ORDER BY at DESC, id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var out []ActivityEntry
	for rows.Next() {
		var e ActivityEntry
		var at int64
		var lastAt sql.NullInt64
		var fields, replies, missing, shortened, rules, unknown string
		if err := rows.Scan(&at, &e.ItemID, &fields, &e.Category, &e.Reason, &e.Model, &e.Action,
			&e.ActionArgs, &e.Outcome, &e.Error, &e.DryRun, &e.Rerun, &e.Count, &lastAt,
			&replies, &missing, &shortened, &e.Detail, &rules, &e.UnknownRules, &unknown); err != nil {
			return nil, err
		}
		e.UnknownLabels = fromJSONList(unknown)
		e.At, e.LastAt = time.UnixMilli(at).UTC(), fromMS(lastAt)
		e.Replies, e.MissingFields, e.ShortenedFields = fromJSONList(replies), fromJSONList(missing), fromJSONList(shortened)
		if e.Rules = fromJSONList(rules); e.Category != "" {
			e.Rules = storedRules(e.Rules)
		}
		if err := json.Unmarshal([]byte(fields), &e.Fields); err != nil {
			e.Fields = nil
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// citedRow is the citation of an item's latest categorised activity row.
type citedRow struct {
	rules   []string
	unknown int
	labels  []string // the unknown labels as cited; none for a row stored before they were kept
}

// citations returns, per item of cls given a category at or after since
// (a zero time: all), the citation of its latest such row in the activity
// log (live or dry run, a rerun or a reused answer included), by item id.
func (s *stateDB) citations(ctx context.Context, cls string, since time.Time) (_ map[string]citedRow, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT item_id, COALESCE(rules,''), COALESCE(unknown_rules,0), COALESCE(unknown_labels,'') FROM activity
WHERE classifier = ? AND item_id IS NOT NULL AND category IS NOT NULL AND at >= ? ORDER BY at, id`, cls, ms(since))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out := map[string]citedRow{}
	for rows.Next() {
		var r citedRow
		var id, rules, labels string
		if err := rows.Scan(&id, &rules, &r.unknown, &labels); err != nil {
			return nil, err
		}
		r.rules, r.labels = fromJSONList(rules), fromJSONList(labels)
		out[id] = r // a later row replaces an earlier one
	}
	return out, rows.Err()
}

// citedLabels returns every label cls's activity log cites, sorted.
func (s *stateDB) citedLabels(ctx context.Context, cls string) (_ []string, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT json_each.value FROM activity, json_each(activity.rules)
WHERE activity.classifier = ? ORDER BY 1`, cls)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var out []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// prune deletes cls's processed and dry-run rows whose item the source last
// listed before processedBefore, and its activity before activityBefore. A
// zero time prunes nothing of that kind.
func (s *stateDB) prune(ctx context.Context, cls string, processedBefore, activityBefore time.Time) error {
	for _, q := range []struct {
		sql string
		at  time.Time
	}{
		{`DELETE FROM processed WHERE classifier = ? AND last_seen < ?`, processedBefore},
		{`DELETE FROM dry_run WHERE classifier = ? AND last_seen < ?`, processedBefore},
		{`DELETE FROM dry_failed WHERE classifier = ? AND last_seen < ?`, processedBefore},
		// A run_failed row is kept while the same error goes on.
		{`DELETE FROM activity WHERE classifier = ? AND COALESCE(last_at, at) < ?`, activityBefore},
	} {
		if q.at.IsZero() {
			continue
		}
		if _, err := s.db.ExecContext(ctx, q.sql, cls, ms(q.at)); err != nil {
			return err
		}
	}
	return nil
}

// forget removes every row of cls.
func (s *stateDB) forget(ctx context.Context, cls string) error {
	for _, table := range []string{"processed", "dry_run", "dry_failed", "activity", "runs", "run_failures", "invalid_reports"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE classifier = ?`, cls); err != nil { // #nosec G202 -- a fixed table name
			return err
		}
	}
	return nil
}

// setRun records cls's last run.
func (s *stateDB) setRun(ctx context.Context, cls string, r RunRecord) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO runs (classifier, started_at, ended_at, status, error, listed, new_items, classified, acted, unclassified, failed, dry_run,
  pages, listing, more_items)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (classifier) DO UPDATE SET started_at = excluded.started_at, ended_at = excluded.ended_at,
  status = excluded.status, error = excluded.error, listed = excluded.listed, new_items = excluded.new_items,
  classified = excluded.classified, acted = excluded.acted, unclassified = excluded.unclassified,
  failed = excluded.failed, dry_run = excluded.dry_run, pages = excluded.pages, listing = excluded.listing,
  more_items = excluded.more_items`,
		cls, ms(r.StartedAt), ms(r.EndedAt), r.Status, nullable(r.Error), r.Listed, r.NewItems, r.Classified,
		r.Acted, r.Unclassified, r.Failed, r.DryRun, nullableInt(r.Pages), nullable(r.Listing), r.MoreItems)
	return err
}

// addRunFailure records a run of cls that failed with errText at now, and
// its detail (the last item's full error of a run stopped by
// stop_after_failures, "" otherwise). When cls has an open run_failed row
// (no run that succeeded since) with the same error and dry-run flag, and
// no activity after it but failed items, that row's count, last_at and
// detail are updated; otherwise a new row is written and becomes the open
// one.
func (s *stateDB) addRunFailure(ctx context.Context, cls, errText, detail string, dryRun bool, now time.Time) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	var open sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT open_row FROM run_failures WHERE classifier = ?`, cls).Scan(&open)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if open.Valid {
		var prevErr string
		var prevDry bool
		// Failed items after the open row (a run stopped by
		// stop_after_failures writes them) do not end it; anything else
		// does.
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(error,''), dry_run FROM activity
WHERE id = ? AND outcome = ? AND NOT EXISTS
  (SELECT 1 FROM activity WHERE classifier = ? AND id > ? AND outcome <> ?)`,
			open.Int64, OutcomeRunFailed, cls, open.Int64, OutcomeFailed).Scan(&prevErr, &prevDry)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		case prevErr == errText && prevDry == dryRun:
			if _, err = tx.ExecContext(ctx, `UPDATE activity SET count = count + 1, last_at = ?, detail = ? WHERE id = ?`,
				ms(now), nullable(detail), open.Int64); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	res, err := tx.ExecContext(ctx, `
INSERT INTO activity (classifier, at, item_id, fields, outcome, error, dry_run, rerun, count, last_at, detail)
VALUES (?, ?, NULL, '{}', ?, ?, ?, 0, 1, ?, ?)`, cls, ms(now), OutcomeRunFailed, nullable(errText), dryRun, ms(now), nullable(detail))
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO run_failures (classifier, open_row) VALUES (?, ?)
ON CONFLICT (classifier) DO UPDATE SET open_row = excluded.open_row`, cls, id); err != nil {
		return err
	}
	return tx.Commit()
}

// failureState is what error notices count for a classifier: its failed
// runs since the last run that did not fail (or since the agent last
// changed its definition), and the time error notices are muted until
// (zero when they are not).
type failureState struct {
	failures   int
	mutedUntil time.Time
}

// runFailuresFrom returns cls's failureState in db; zero when it has none.
func runFailuresFrom(ctx context.Context, db *sql.DB, cls string) (failureState, error) {
	var f failureState
	var muted sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT failures, muted_until FROM run_failures WHERE classifier = ?`, cls).Scan(&f.failures, &muted)
	if errors.Is(err, sql.ErrNoRows) {
		return failureState{}, nil
	}
	f.mutedUntil = fromMS(muted)
	return f, err
}

// setRunFailures stores cls's failureState.
func (s *stateDB) setRunFailures(ctx context.Context, cls string, f failureState) error {
	var muted any
	if !f.mutedUntil.IsZero() {
		muted = ms(f.mutedUntil)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO run_failures (classifier, failures, muted_until) VALUES (?, ?, ?)
ON CONFLICT (classifier) DO UPDATE SET failures = excluded.failures, muted_until = excluded.muted_until`, cls, f.failures, muted)
	return err
}

// runSucceeded records a run of cls that did not fail: the failure count is
// reset (a mute stays until it expires) and the next failure starts a new
// run_failed row.
func (s *stateDB) runSucceeded(ctx context.Context, cls string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE run_failures SET failures = 0, open_row = NULL WHERE classifier = ?`, cls)
	return err
}

// markInvalidReported records that cls's definition file with content hash
// was reported as not valid; it returns false when that content was
// reported already (a restart, or the same edit read again).
func (s *stateDB) markInvalidReported(ctx context.Context, cls, hash string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO invalid_reports (classifier, hash) VALUES (?, ?)
ON CONFLICT (classifier) DO UPDATE SET hash = excluded.hash WHERE invalid_reports.hash <> excluded.hash`, cls, hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// clearInvalidReported forgets that cls's definition file was reported as
// not valid: it is valid again, so the same broken content reports anew.
func (s *stateDB) clearInvalidReported(ctx context.Context, cls string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM invalid_reports WHERE classifier = ?`, cls)
	return err
}

// clearRunFailures resets cls's failure count and lifts its mute: the agent
// changed the definition.
func (s *stateDB) clearRunFailures(ctx context.Context, cls string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE run_failures SET failures = 0, muted_until = NULL WHERE classifier = ?`, cls)
	return err
}

// lastRunFrom returns cls's last run in db, or nil when it has none. A
// state.db whose runs table predates the listing columns (read without the
// service having opened it, as Inspect does) is read without them.
func lastRunFrom(ctx context.Context, db *sql.DB, cls string) (*RunRecord, error) {
	const base = `SELECT started_at, ended_at, status, error, listed, new_items, classified, acted, unclassified, failed, dry_run`
	var r RunRecord
	var started, ended sql.NullInt64
	var errText sql.NullString
	err := db.QueryRowContext(ctx, base+`, COALESCE(pages, 0), COALESCE(listing, ''), COALESCE(more_items, 0)
  FROM runs WHERE classifier = ?`, cls).Scan(&started, &ended, &r.Status, &errText,
		&r.Listed, &r.NewItems, &r.Classified, &r.Acted, &r.Unclassified, &r.Failed, &r.DryRun,
		&r.Pages, &r.Listing, &r.MoreItems)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		r = RunRecord{}
		err = db.QueryRowContext(ctx, base+` FROM runs WHERE classifier = ?`, cls).Scan(&started, &ended, &r.Status, &errText,
			&r.Listed, &r.NewItems, &r.Classified, &r.Acted, &r.Unclassified, &r.Failed, &r.DryRun)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.StartedAt, r.EndedAt, r.Error = fromMS(started), fromMS(ended), errText.String
	return &r, nil
}

// counts returns the number of cls's processed items (live decisions) by
// status.
func (s *stateDB) counts(ctx context.Context, cls string) (map[string]int, error) {
	return s.countBy(ctx, `SELECT status, COUNT(*) FROM processed WHERE classifier = ? GROUP BY status`, cls)
}

// dryCounts returns the number of cls's dry-run decisions by category,
// Unclassified for the items the model gave no category.
func (s *stateDB) dryCounts(ctx context.Context, cls string) (map[string]int, error) {
	return s.countBy(ctx, `SELECT COALESCE(category, '`+Unclassified+`'), COUNT(*) FROM dry_run WHERE classifier = ? GROUP BY 1`, cls)
}

// countBy runs query, which selects a key and a count for classifier cls,
// into a map (empty, never nil, when nothing matches).
func (s *stateDB) countBy(ctx context.Context, query, cls string) (_ map[string]int, err error) {
	rows, err := s.db.QueryContext(ctx, query, cls)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out := map[string]int{}
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		out[key] = n
	}
	return out, rows.Err()
}
