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
	read *sql.DB
}

// Record contains an embedding and optional JSON metadata.
type Record struct {
	ID       string          `json:"id"`
	Vector   Vector          `json:"vector"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Text     string          `json:"text,omitempty"`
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
	var journal string
	if err := conn.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&journal); err != nil {
		conn.Close()
		return nil, fmt.Errorf("enable WAL: %w", err)
	}
	if journal != "wal" {
		conn.Close()
		return nil, fmt.Errorf("could not enable WAL, SQLite selected %q", journal)
	}
	read, err := openReadPool(dsn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("open read pool: %w", err)
	}
	return &DB{conn: conn, read: read}, nil
}

// OpenReadOnly opens an existing TinyVec database without creating or migrating it.
func OpenReadOnly(ctx context.Context, path string) (*DB, error) {
	dsn, err := databaseURI(path)
	if err != nil {
		return nil, err
	}
	read, err := openReadPool(dsn)
	if err != nil {
		return nil, err
	}
	var version int
	if err := read.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		read.Close()
		return nil, fmt.Errorf("open read-only database: %w", err)
	}
	if version != schemaVersion {
		read.Close()
		return nil, fmt.Errorf("read-only open requires schema version %d (database is version %d)", schemaVersion, version)
	}
	rows, err := read.QueryContext(ctx, collectionInfoSQL+` LIMIT 0`)
	if err != nil {
		read.Close()
		return nil, fmt.Errorf("read collections: %w", err)
	}
	if err := rows.Close(); err != nil {
		read.Close()
		return nil, err
	}
	return &DB{conn: read, read: read}, nil
}

func openReadPool(dsn url.URL) (*sql.DB, error) {
	dsn.RawQuery = (url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}).Encode()
	read, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	read.SetMaxOpenConns(4)
	return read, nil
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

const schemaVersion = 4

func initSchema(ctx context.Context, conn *sql.DB) error {
	var version int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version == schemaVersion {
		return nil
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > schemaVersion {
		return fmt.Errorf("unsupported database schema version %d (supported through %d)", version, schemaVersion)
	}
	if version == 0 {
		if err := migrateFromUnversioned(ctx, tx); err != nil {
			return err
		}
	}
	if version < 2 {
		if _, err := tx.ExecContext(ctx, `
			ALTER TABLE collections ADD COLUMN metric TEXT NOT NULL DEFAULT 'cosine' CHECK (metric IN ('cosine', 'dot', 'euclidean'));
			PRAGMA user_version = 2;`); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err := tx.ExecContext(ctx, annSchema); err != nil {
			return err
		}
	}
	if version < 4 {
		if _, err := tx.ExecContext(ctx, textSchema); err != nil {
			return err
		}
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
	if db.conn == db.read {
		return db.read.Close()
	}
	return errors.Join(db.read.Close(), db.conn.Close())
}

// CreateCollection creates a named collection with a fixed vector dimension.
func (db *DB) CreateCollection(ctx context.Context, name string, dimension int) error {
	return db.CreateCollectionWithMetric(ctx, name, dimension, MetricCosine)
}

// CreateCollectionWithMetric creates a collection with a fixed dimension and metric.
func (db *DB) CreateCollectionWithMetric(ctx context.Context, name string, dimension int, metric Metric) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("collection name is required")
	}
	if dimension <= 0 {
		return errors.New("dimension must be positive")
	}
	if metric != MetricCosine && metric != MetricDot && metric != MetricEuclidean {
		return fmt.Errorf("unknown distance metric %q", metric)
	}
	result, err := db.conn.ExecContext(ctx, `
		INSERT INTO collections (name, dimension, metric) VALUES (?, ?, ?)
		ON CONFLICT (name) DO NOTHING`, name, dimension, metric)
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
	config, err := getCollectionConfig(ctx, conn, name)
	return config.dimension, err
}

type collectionConfig struct {
	dimension int
	metric    Metric
}

func getCollectionConfig(ctx context.Context, conn queryRower, name string) (collectionConfig, error) {
	var config collectionConfig
	err := conn.QueryRowContext(ctx, `SELECT dimension, metric FROM collections WHERE name = ?`, name).Scan(&config.dimension, &config.metric)
	if errors.Is(err, sql.ErrNoRows) {
		return collectionConfig{}, fmt.Errorf("%w: %q", ErrCollectionNotFound, name)
	}
	return config, err
}

const upsertSQL = `
	INSERT INTO records (collection, id, vector, norm, metadata, text) VALUES (?, ?, ?, ?, ?, ?)
	ON CONFLICT (collection, id) DO UPDATE
	SET vector = excluded.vector, norm = excluded.norm, metadata = excluded.metadata, text = excluded.text`

func recordValues(collection string, config collectionConfig, record Record) ([]any, error) {
	if strings.TrimSpace(record.ID) == "" {
		return nil, errors.New("record ID is required")
	}
	if len(record.Metadata) > 0 && !json.Valid(record.Metadata) {
		return nil, errors.New("metadata must be valid JSON")
	}
	norm, err := config.norm(record.Vector)
	if err != nil {
		return nil, err
	}
	if norm == 0 {
		// Preserve the legacy positive norm constraint. Dot and Euclidean search
		// do not use the stored norm.
		norm = 1
	}
	var metadata []byte
	if len(record.Metadata) > 0 {
		metadata = record.Metadata
	}
	return []any{collection, record.ID, encodeVector(record.Vector), norm, metadata, record.Text}, nil
}

func encodeVector(vector []float32) []byte {
	blob := make([]byte, 0, len(vector)*4)
	for _, value := range vector {
		blob = binary.LittleEndian.AppendUint32(blob, math.Float32bits(value))
	}
	return blob
}

// Upsert inserts a record or replaces its vector and metadata.
func (db *DB) Upsert(ctx context.Context, collection string, record Record) error {
	return db.UpsertBatch(ctx, collection, []Record{record})
}

// Get retrieves a record by ID, including its original embedding.
func (db *DB) Get(ctx context.Context, collection, id string) (Record, error) {
	return getRecord(ctx, db.read, collection, id)
}

func getRecord(ctx context.Context, conn queryRower, collection, id string) (Record, error) {
	var blob, metadata []byte
	var dimension int
	var text string
	err := conn.QueryRowContext(ctx, `
		SELECT r.vector, r.metadata, c.dimension, r.text
		FROM records AS r JOIN collections AS c ON c.name = r.collection
		WHERE r.collection = ? AND r.id = ?`, collection, id).Scan(&blob, &metadata, &dimension, &text)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, missingRecord(ctx, conn, collection, id)
	}
	if err != nil {
		return Record{}, err
	}
	vector, err := decodeVector(id, blob, dimension, nil)
	if err != nil {
		return Record{}, err
	}
	return Record{ID: id, Vector: vector, Metadata: metadata, Text: text}, nil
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
	return db.DeleteBatch(ctx, collection, []string{id})
}

func missingRecord(ctx context.Context, conn queryRower, collection, id string) error {
	if _, err := collectionDimension(ctx, conn, collection); err != nil {
		return err
	}
	return fmt.Errorf("%w: %q in collection %q", ErrRecordNotFound, id, collection)
}

func decodeComponent(blob []byte) float32 {
	return math.Float32frombits(binary.LittleEndian.Uint32(blob))
}
