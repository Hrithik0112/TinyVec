package tinyvec

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Backup writes a consistent copy of the entire database to a new file.
func (db *DB) Backup(ctx context.Context, destination string) error {
	return copyDatabase(ctx, db.conn, destination, false)
}

// Restore copies a TinyVec backup to a new file and checks it before publishing.
// Older supported schemas are upgraded in the copy.
func Restore(ctx context.Context, source, destination string) error {
	dsn, err := databaseURI(source)
	if err != nil {
		return err
	}
	dsn.RawQuery = "mode=ro"
	conn, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return err
	}
	defer conn.Close()
	return copyDatabase(ctx, conn, destination, true)
}

func copyDatabase(ctx context.Context, source *sql.DB, destination string, restore bool) error {
	if destination == "" {
		return errors.New("destination path is required")
	}
	destination, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(destination); err == nil {
		return fmt.Errorf("destination %q: %w", destination, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".tinyvec-copy-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	temp := filepath.Join(dir, "copy.db")
	uri, err := databaseURI(temp)
	if err != nil {
		return err
	}
	if _, err := source.ExecContext(ctx, `VACUUM INTO ?`, uri.String()); err != nil {
		return fmt.Errorf("snapshot database: %w", err)
	}
	if restore {
		if err := validateRestore(ctx, temp); err != nil {
			return fmt.Errorf("restore database: %w", err)
		}
	}
	file, err := os.OpenFile(temp, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Publishing with a hard link fails atomically if another caller creates
	// the destination while the copy is being written.
	return os.Link(temp, destination)
}

func validateRestore(ctx context.Context, path string) error {
	uri, err := databaseURI(path)
	if err != nil {
		return err
	}
	uri.RawQuery = "mode=rw"
	conn, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer conn.Close()
	var result string
	if err := conn.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity check failed: %s", result)
	}
	var orphanTable string
	if err := conn.QueryRowContext(ctx, `SELECT "table" FROM pragma_foreign_key_check LIMIT 1`).Scan(&orphanTable); err == nil {
		return fmt.Errorf("foreign key check failed for %q", orphanTable)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT c.name, c.dimension, r.collection, r.id, r.vector, r.norm, r.metadata
		FROM collections AS c JOIN records AS r ON r.collection = c.name LIMIT 0`)
	if err != nil {
		return fmt.Errorf("invalid TinyVec schema: %w", err)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := initSchema(ctx, conn); err != nil {
		return err
	}
	rows, err = conn.QueryContext(ctx, `SELECT field FROM metadata_indexes LIMIT 0`)
	if err != nil {
		return fmt.Errorf("invalid TinyVec metadata index schema: %w", err)
	}
	return rows.Close()
}
