package tinyvec

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
)

const textSchema = `
	ALTER TABLE records ADD COLUMN text TEXT NOT NULL DEFAULT '';
	CREATE TABLE record_text (
		rowid INTEGER PRIMARY KEY, collection TEXT NOT NULL, id TEXT NOT NULL,
		UNIQUE (collection, id)
	);
	CREATE VIRTUAL TABLE record_fts USING fts5(body);
	CREATE TRIGGER fts_record_insert AFTER INSERT ON records WHEN new.text <> '' BEGIN
		INSERT INTO record_text (collection, id) VALUES (new.collection, new.id);
		INSERT INTO record_fts (rowid, body) VALUES (last_insert_rowid(), new.text);
	END;
	CREATE TRIGGER fts_record_delete BEFORE DELETE ON records WHEN old.text <> '' BEGIN
		DELETE FROM record_fts WHERE rowid = (SELECT rowid FROM record_text WHERE collection = old.collection AND id = old.id);
		DELETE FROM record_text WHERE collection = old.collection AND id = old.id;
	END;
	CREATE TRIGGER fts_record_update AFTER UPDATE OF text, collection ON records WHEN old.text <> new.text OR old.collection <> new.collection BEGIN
		DELETE FROM record_fts WHERE rowid = (SELECT rowid FROM record_text WHERE collection = old.collection AND id = old.id);
		DELETE FROM record_text WHERE collection = old.collection AND id = old.id;
		INSERT INTO record_text (collection, id) SELECT new.collection, new.id WHERE new.text <> '';
		INSERT INTO record_fts (rowid, body) SELECT last_insert_rowid(), new.text WHERE new.text <> '';
	END;
	PRAGMA user_version = 4;
`

// SearchText ranks matching record text using SQLite FTS5 BM25. Query accepts
// FTS5 syntax, including quoted phrases. Higher returned scores rank first.
func (db *DB) SearchText(ctx context.Context, collection, query string, k int, options SearchOptions) ([]Match, error) {
	tx, err := db.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := collectionDimension(ctx, tx, collection); err != nil {
		return nil, err
	}
	return searchText(ctx, tx, collection, query, k, options)
}

func searchText(ctx context.Context, tx *sql.Tx, collection, query string, k int, options SearchOptions) ([]Match, error) {
	if k <= 0 {
		return nil, errors.New("k must be positive")
	}
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("text query is required")
	}
	condition, filterArgs, err := compileSearchFilter(options)
	if err != nil {
		return nil, err
	}
	args := append([]any{query, collection}, filterArgs...)
	args = append(args, k)
	rows, err := tx.QueryContext(ctx, `
		SELECT r.id, -bm25(record_fts) AS score, r.metadata FROM record_fts
		JOIN record_text AS t ON t.rowid = record_fts.rowid
		JOIN records AS r ON r.collection = t.collection AND r.id = t.id
		WHERE record_fts MATCH ? AND r.collection = ?`+condition+` ORDER BY score DESC, r.id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := make([]Match, 0)
	for rows.Next() {
		var match Match
		var metadata []byte
		if err := rows.Scan(&match.ID, &match.Score, &metadata); err != nil {
			return nil, err
		}
		match.Metadata = metadata
		matches = append(matches, match)
	}
	return matches, rows.Err()
}

// SearchHybrid fuses BM25 and exact vector results using reciprocal rank fusion.
// Both retrieval methods use the same database snapshot and metadata filters.
func (db *DB) SearchHybrid(ctx context.Context, collection, query string, vector []float32, k int, options SearchOptions) ([]Match, error) {
	if k <= 0 {
		return nil, errors.New("k must be positive")
	}
	tx, err := db.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	config, err := getCollectionConfig(ctx, tx, collection)
	if err != nil {
		return nil, err
	}
	limit := max(k, 50)
	textMatches, err := searchText(ctx, tx, collection, query, limit, options)
	if err != nil {
		return nil, err
	}
	vectorMatches, err := searchExact(ctx, tx, collection, config, vector, limit, options)
	if err != nil {
		return nil, err
	}
	fused := make(map[string]Match)
	for _, matches := range [][]Match{textMatches, vectorMatches} {
		for i, match := range matches {
			match.Score = fused[match.ID].Score + 1/float64(61+i)
			fused[match.ID] = match
		}
	}
	results := make([]Match, 0, len(fused))
	for _, match := range fused {
		results = append(results, match)
	}
	sort.Slice(results, func(i, j int) bool { return ranksBefore(results[i], results[j]) })
	return results[:min(k, len(results))], nil
}
