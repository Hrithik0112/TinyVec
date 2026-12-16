package tinyvec

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// UpsertBatch writes all records in one transaction. Repeated IDs are applied
// in input order, so the last record with an ID wins.
func (db *DB) UpsertBatch(ctx context.Context, collection string, records []Record) error {
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	config, err := getCollectionConfig(ctx, tx, collection)
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, upsertSQL)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, record := range records {
		values, err := recordValues(collection, config, record)
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, values...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteBatch deletes all requested records atomically. Repeated IDs are ignored.
// If an ID is missing, the deletion is rolled back.
func (db *DB) DeleteBatch(ctx context.Context, collection string, ids []string) error {
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := collectionDimension(ctx, tx, collection); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `DELETE FROM records WHERE collection = ? AND id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	seen := make(map[string]bool)
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		result, err := stmt.ExecContext(ctx, collection, id)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("%w: %q in collection %q", ErrRecordNotFound, id, collection)
		}
	}
	return tx.Commit()
}

// GetBatch reads records in request order, including repeated IDs, from one
// snapshot. It returns an error if any ID is missing.
func (db *DB) GetBatch(ctx context.Context, collection string, ids []string) ([]Record, error) {
	tx, err := db.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := collectionDimension(ctx, tx, collection); err != nil {
		return nil, err
	}
	records := make([]Record, 0, len(ids))
	for _, id := range ids {
		record, err := getRecord(ctx, tx, collection, id)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

// SearchBatch runs exact queries in input order against one collection snapshot.
func (db *DB) SearchBatch(ctx context.Context, collection string, vectors []Vector, k int, options SearchOptions) ([][]Match, error) {
	if k <= 0 {
		return nil, errors.New("k must be positive")
	}
	query, args, err := exactSearchQuery(collection, options)
	if err != nil {
		return nil, err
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
	results := make([][]Match, 0, len(vectors))
	for i, vector := range vectors {
		matches, err := searchVectors(ctx, tx, config, vector, k, query, args)
		if err != nil {
			return nil, fmt.Errorf("query %d: %w", i, err)
		}
		results = append(results, matches)
	}
	return results, nil
}
