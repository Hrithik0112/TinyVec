package tinyvec

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

var (
	ErrCollectionExists   = errors.New("collection already exists")
	ErrCollectionNotFound = errors.New("collection not found")
	ErrRecordNotFound     = errors.New("record not found")
)

// DB is a local vector database backed by a SQLite file.
type DB struct {
	conn *sql.DB
}

// Record contains an embedding and optional JSON metadata.
type Record struct {
	ID       string          `json:"id"`
	Vector   Vector          `json:"vector"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// Open opens or creates the database at path.
func Open(ctx context.Context, path string) (*DB, error) {
	dsn, err := databaseURI(path)
	if err != nil {
		return nil, err
	}
	dsn.RawQuery = (url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)"},
		"_txlock": {"immediate"},
	}).Encode()
	conn, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	conn.SetMaxOpenConns(1)
	if err := initSchema(ctx, conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("initialize database: %w", err)
	}
	return &DB{conn: conn}, nil
}

func databaseURI(path string) (url.URL, error) {
	if path == "" {
		return url.URL{}, errors.New("database path is required")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return url.URL{}, err
	}
	uriPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	return url.URL{Scheme: "file", Path: uriPath}, nil
}

const schemaVersion = 1

func initSchema(ctx context.Context, conn *sql.DB) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	switch version {
	case schemaVersion:
		return tx.Commit()
	case 0:
		if err := migrateFromUnversioned(ctx, tx); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported database schema version %d (supported through %d)", version, schemaVersion)
	}
	return tx.Commit()
}

func migrateFromUnversioned(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS collections (
			name TEXT PRIMARY KEY NOT NULL,
			dimension INTEGER NOT NULL CHECK (dimension > 0)
		);
		CREATE TABLE IF NOT EXISTS records (
			collection TEXT NOT NULL REFERENCES collections(name),
			id TEXT NOT NULL,
			vector BLOB NOT NULL,
			norm REAL NOT NULL CHECK (norm > 0),
			metadata BLOB,
			PRIMARY KEY (collection, id)
		) WITHOUT ROWID;
		CREATE TABLE metadata_indexes (field BLOB PRIMARY KEY NOT NULL) WITHOUT ROWID;
		PRAGMA user_version = 1;
	`)
	return err
}

// Close releases the database connection.
func (db *DB) Close() error {
	return db.conn.Close()
}

// CreateCollection creates a named collection with a fixed vector dimension.
func (db *DB) CreateCollection(ctx context.Context, name string, dimension int) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("collection name is required")
	}
	if dimension <= 0 {
		return errors.New("dimension must be positive")
	}
	result, err := db.conn.ExecContext(ctx, `
		INSERT INTO collections (name, dimension) VALUES (?, ?)
		ON CONFLICT (name) DO NOTHING`, name, dimension)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return fmt.Errorf("%w: %q", ErrCollectionExists, name)
	}
	return err
}

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func collectionDimension(ctx context.Context, conn queryRower, name string) (int, error) {
	var dimension int
	err := conn.QueryRowContext(ctx, `SELECT dimension FROM collections WHERE name = ?`, name).Scan(&dimension)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: %q", ErrCollectionNotFound, name)
	}
	return dimension, err
}

const upsertSQL = `
	INSERT INTO records (collection, id, vector, norm, metadata) VALUES (?, ?, ?, ?, ?)
	ON CONFLICT (collection, id) DO UPDATE
	SET vector = excluded.vector, norm = excluded.norm, metadata = excluded.metadata`

func recordValues(collection string, dimension int, record Record) ([]any, error) {
	if strings.TrimSpace(record.ID) == "" {
		return nil, errors.New("record ID is required")
	}
	if len(record.Metadata) > 0 && !json.Valid(record.Metadata) {
		return nil, errors.New("metadata must be valid JSON")
	}
	norm, err := vectorNorm(record.Vector, dimension)
	if err != nil {
		return nil, err
	}
	vector := make([]byte, 0, len(record.Vector)*4)
	for _, value := range record.Vector {
		vector = binary.LittleEndian.AppendUint32(vector, math.Float32bits(value))
	}
	var metadata []byte
	if len(record.Metadata) > 0 {
		metadata = record.Metadata
	}
	return []any{collection, record.ID, vector, norm, metadata}, nil
}

// Upsert inserts a record or replaces its vector and metadata.
func (db *DB) Upsert(ctx context.Context, collection string, record Record) error {
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	dimension, err := collectionDimension(ctx, tx, collection)
	if err != nil {
		return err
	}
	values, err := recordValues(collection, dimension, record)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, upsertSQL, values...); err != nil {
		return err
	}
	return tx.Commit()
}

// Get retrieves a record by ID, including its original embedding.
func (db *DB) Get(ctx context.Context, collection, id string) (Record, error) {
	var blob, metadata []byte
	var dimension int
	err := db.conn.QueryRowContext(ctx, `
		SELECT r.vector, r.metadata, c.dimension
		FROM records AS r JOIN collections AS c ON c.name = r.collection
		WHERE r.collection = ? AND r.id = ?`, collection, id).Scan(&blob, &metadata, &dimension)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, db.missingRecord(ctx, collection, id)
	}
	if err != nil {
		return Record{}, err
	}
	vector, err := decodeVector(id, blob, dimension, nil)
	if err != nil {
		return Record{}, err
	}
	return Record{ID: id, Vector: vector, Metadata: metadata}, nil
}

func decodeVector(id string, blob []byte, dimension int, vector Vector) (Vector, error) {
	if len(blob)%4 != 0 || len(blob)/4 != dimension {
		return nil, fmt.Errorf("record %q has an invalid stored vector", id)
	}
	if cap(vector) < dimension {
		vector = make(Vector, dimension)
	}
	vector = vector[:dimension]
	for i := range vector {
		vector[i] = decodeComponent(blob[i*4:])
	}
	return vector, nil
}

// Delete removes a record by ID.
func (db *DB) Delete(ctx context.Context, collection, id string) error {
	result, err := db.conn.ExecContext(ctx, `DELETE FROM records WHERE collection = ? AND id = ?`, collection, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return db.missingRecord(ctx, collection, id)
	}
	return err
}

func (db *DB) missingRecord(ctx context.Context, collection, id string) error {
	if _, err := collectionDimension(ctx, db.conn, collection); err != nil {
		return err
	}
	return fmt.Errorf("%w: %q in collection %q", ErrRecordNotFound, id, collection)
}

func decodeComponent(blob []byte) float32 {
	return math.Float32frombits(binary.LittleEndian.Uint32(blob))
}
