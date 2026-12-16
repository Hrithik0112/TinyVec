package tinyvec

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
)

// ExportJSONL writes records in ascending ID order and returns the number of
// complete records written. An error can leave partial output in destination.
func (db *DB) ExportJSONL(ctx context.Context, collection string, destination io.Writer) (int, error) {
	rows, err := db.read.QueryContext(ctx, `
		SELECT c.dimension, r.id, r.vector, r.metadata, r.text
		FROM collections AS c LEFT JOIN records AS r ON r.collection = c.name
		WHERE c.name = ? ORDER BY r.id`, collection)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	encoder := json.NewEncoder(destination)
	count := 0
	found := false
	for rows.Next() {
		found = true
		var dimension int
		var id sql.NullString
		var blob, metadata []byte
		var text sql.NullString
		if err := rows.Scan(&dimension, &id, &blob, &metadata, &text); err != nil {
			return count, err
		}
		if !id.Valid {
			break
		}
		vector, err := decodeVector(id.String, blob, dimension, nil)
		if err != nil {
			return count, err
		}
		if err := encoder.Encode(Record{ID: id.String, Vector: vector, Metadata: metadata, Text: text.String}); err != nil {
			return count, fmt.Errorf("write record %q: %w", id.String, err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return count, err
	}
	if !found {
		return 0, fmt.Errorf("%w: %q", ErrCollectionNotFound, collection)
	}
	return count, nil
}
