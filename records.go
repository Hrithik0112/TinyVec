package tinyvec

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// RecordSummary contains the fields returned when browsing a collection.
type RecordSummary struct {
	ID       string          `json:"id"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// RecordPage contains records in ascending ID order. NextAfter is the cursor
// for the next page and is empty when the current page is the last one.
type RecordPage struct {
	Records   []RecordSummary `json:"records"`
	NextAfter string          `json:"next_after,omitempty"`
}

// ListRecords lists up to limit records with IDs strictly greater than after.
// Pass an empty after value to start at the first record. Each call reads the
// current database state, so writes between pages can affect later pages.
func (db *DB) ListRecords(ctx context.Context, collection, after string, limit int) (RecordPage, error) {
	if limit <= 0 {
		return RecordPage{}, errors.New("limit must be positive")
	}
	rows, err := db.read.QueryContext(ctx, `
		SELECT r.id, r.metadata
		FROM collections AS c LEFT JOIN records AS r ON r.collection = c.name AND r.id > ?
		WHERE c.name = ? ORDER BY r.id`, after, collection)
	if err != nil {
		return RecordPage{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return RecordPage{}, err
		}
		return RecordPage{}, fmt.Errorf("%w: %q", ErrCollectionNotFound, collection)
	}

	page := RecordPage{Records: make([]RecordSummary, 0)}
	for {
		if len(page.Records) == limit {
			page.NextAfter = page.Records[limit-1].ID
			break
		}
		var id sql.NullString
		var metadata []byte
		if err := rows.Scan(&id, &metadata); err != nil {
			return RecordPage{}, err
		}
		if !id.Valid {
			break
		}
		page.Records = append(page.Records, RecordSummary{ID: id.String, Metadata: metadata})
		if !rows.Next() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return RecordPage{}, err
	}
	return page, nil
}
