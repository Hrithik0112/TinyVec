package tinyvec

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ImportJSONL upserts one record per nonblank line in a single transaction.
// On success it returns the number of input records, including repeated IDs.
func (db *DB) ImportJSONL(ctx context.Context, collection string, source io.Reader) (int, error) {
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	dimension, err := collectionDimension(ctx, tx, collection)
	if err != nil {
		return 0, err
	}
	statement, err := tx.PrepareContext(ctx, upsertSQL)
	if err != nil {
		return 0, err
	}
	defer statement.Close()

	reader := bufio.NewReader(source)
	count := 0
	for lineNumber := 1; ; lineNumber++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return 0, fmt.Errorf("read line %d: %w", lineNumber, readErr)
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var record Record
			if err := json.Unmarshal(line, &record); err != nil {
				return 0, fmt.Errorf("line %d: %w", lineNumber, err)
			}
			values, err := recordValues(collection, dimension, record)
			if err != nil {
				return 0, fmt.Errorf("line %d: %w", lineNumber, err)
			}
			if _, err := statement.ExecContext(ctx, values...); err != nil {
				return 0, fmt.Errorf("line %d: %w", lineNumber, err)
			}
			count++
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}
