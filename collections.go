package tinyvec

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// CollectionInfo describes a collection and its current record count.
type CollectionInfo struct {
	Name        string `json:"name"`
	Dimension   int    `json:"dimension"`
	Metric      Metric `json:"metric"`
	RecordCount int64  `json:"record_count"`
}

const collectionInfoSQL = `
	SELECT name, dimension, metric, (SELECT COUNT(*) FROM records WHERE collection = c.name)
	FROM collections AS c`

// RenameCollection changes a collection's name without changing its records.
func (db *DB) RenameCollection(ctx context.Context, name, newName string) error {
	if strings.TrimSpace(newName) == "" {
		return errors.New("collection name is required")
	}
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := collectionDimension(ctx, tx, name); err != nil {
		return err
	}
	if name == newName {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE OR IGNORE collections SET name = ? WHERE name = ?`, newName, name)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%w: %q", ErrCollectionExists, newName)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE records SET collection = ? WHERE collection = ?`, newName, name); err != nil {
		return err
	}
	return tx.Commit()
}

// DropCollection removes a collection and all its records in one transaction.
func (db *DB) DropCollection(ctx context.Context, name string) error {
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM records WHERE collection = ?`, name); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM collections WHERE name = ?`, name)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%w: %q", ErrCollectionNotFound, name)
	}
	return tx.Commit()
}

// ListCollections returns all collections in ascending name order.
func (db *DB) ListCollections(ctx context.Context) ([]CollectionInfo, error) {
	rows, err := db.read.QueryContext(ctx, collectionInfoSQL+` ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	infos := make([]CollectionInfo, 0)
	for rows.Next() {
		var info CollectionInfo
		if err := rows.Scan(&info.Name, &info.Dimension, &info.Metric, &info.RecordCount); err != nil {
			return nil, err
		}
		infos = append(infos, info)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return infos, nil
}

// CollectionInfo returns the dimension and record count for a named collection.
func (db *DB) CollectionInfo(ctx context.Context, collection string) (CollectionInfo, error) {
	var info CollectionInfo
	err := db.read.QueryRowContext(ctx, collectionInfoSQL+` WHERE name = ?`, collection).
		Scan(&info.Name, &info.Dimension, &info.Metric, &info.RecordCount)
	if errors.Is(err, sql.ErrNoRows) {
		return CollectionInfo{}, fmt.Errorf("%w: %q", ErrCollectionNotFound, collection)
	}
	return info, err
}
