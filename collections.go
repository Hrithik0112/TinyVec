package tinyvec

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CollectionInfo describes a collection and its current record count.
type CollectionInfo struct {
	Name        string `json:"name"`
	Dimension   int    `json:"dimension"`
	RecordCount int64  `json:"record_count"`
}

const collectionInfoSQL = `
	SELECT name, dimension, (SELECT COUNT(*) FROM records WHERE collection = c.name)
	FROM collections AS c`

// ListCollections returns all collections in ascending name order.
func (db *DB) ListCollections(ctx context.Context) ([]CollectionInfo, error) {
	rows, err := db.conn.QueryContext(ctx, collectionInfoSQL+` ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	infos := make([]CollectionInfo, 0)
	for rows.Next() {
		var info CollectionInfo
		if err := rows.Scan(&info.Name, &info.Dimension, &info.RecordCount); err != nil {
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
	err := db.conn.QueryRowContext(ctx, collectionInfoSQL+` WHERE name = ?`, collection).
		Scan(&info.Name, &info.Dimension, &info.RecordCount)
	if errors.Is(err, sql.ErrNoRows) {
		return CollectionInfo{}, fmt.Errorf("%w: %q", ErrCollectionNotFound, collection)
	}
	return info, err
}
