package tinyvec

import (
	"context"
	"crypto/sha256"
	"fmt"
)

// CreateMetadataIndex indexes a top-level field across all collections.
// SQLite maintains the index as records are written or deleted.
func (db *DB) CreateMetadataIndex(ctx context.Context, field string) error {
	return db.changeMetadataIndex(ctx, field, true)
}

// DropMetadataIndex removes the index for a field.
func (db *DB) DropMetadataIndex(ctx context.Context, field string) error {
	return db.changeMetadataIndex(ctx, field, false)
}

func (db *DB) changeMetadataIndex(ctx context.Context, field string, create bool) error {
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	name := fmt.Sprintf("tinyvec_metadata_%x", sha256.Sum256([]byte(field)))
	if create {
		if _, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS "+name+" ON records (collection, "+metadataExpression(field)+")"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_indexes (field) VALUES (?) ON CONFLICT DO NOTHING`, []byte(field)); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS "+name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM metadata_indexes WHERE field = ?`, []byte(field)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListMetadataIndexes returns indexed field names in ascending byte order.
func (db *DB) ListMetadataIndexes(ctx context.Context) ([]string, error) {
	rows, err := db.read.QueryContext(ctx, `SELECT field FROM metadata_indexes ORDER BY field`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fields := make([]string, 0)
	for rows.Next() {
		var field []byte
		if err := rows.Scan(&field); err != nil {
			return nil, err
		}
		fields = append(fields, string(field))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return fields, nil
}
