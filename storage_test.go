package tinyvec

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestUnversionedMigrationAndBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.ExecContext(ctx, `
		CREATE TABLE collections (name TEXT PRIMARY KEY NOT NULL, dimension INTEGER NOT NULL CHECK (dimension > 0));
		CREATE TABLE records (
			collection TEXT NOT NULL REFERENCES collections(name), id TEXT NOT NULL, vector BLOB NOT NULL,
			norm REAL NOT NULL CHECK (norm > 0), metadata BLOB, PRIMARY KEY (collection, id)
		) WITHOUT ROWID;
		INSERT INTO collections VALUES ('docs', 2), ('empty', 3);
		INSERT INTO records VALUES ('docs', 'legacy', X'0000803f00000000', 1, CAST('{"year":2024}' AS BLOB));`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err := db.conn.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != schemaVersion {
		t.Fatalf("schema version = %d, %v", version, err)
	}
	if err := db.CreateMetadataIndex(ctx, "year"); err != nil {
		t.Fatal(err)
	}
	if err := db.RenameCollection(ctx, "docs", "empty"); !errors.Is(err, ErrCollectionExists) {
		t.Fatalf("rename collision: %v", err)
	}
	if err := db.RenameCollection(ctx, "docs", "archive"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CollectionInfo(ctx, "docs"); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("old collection: %v", err)
	}
	if _, err := db.conn.ExecContext(ctx, `PRAGMA journal_mode = WAL`); err != nil {
		t.Fatal(err)
	}
	record := Record{ID: "wal", Vector: Vector{1, 1}, Metadata: json.RawMessage(`{"year":2025}`)}
	if err := db.Upsert(ctx, "archive", record); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(dir, "archive #1?.db")
	if err := db.Backup(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := db.Backup(ctx, snapshot); !errors.Is(err, os.ErrExist) {
		t.Fatalf("backup overwrite: %v", err)
	}
	if err := db.DropCollection(ctx, "archive"); err != nil {
		t.Fatal(err)
	}
	if err := db.DropCollection(ctx, "archive"); !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("drop missing collection: %v", err)
	}
	restoredPath := filepath.Join(dir, "restored.db")
	if err := Restore(ctx, snapshot, restoredPath); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, snapshot, restoredPath); !errors.Is(err, os.ErrExist) {
		t.Fatalf("restore overwrite: %v", err)
	}
	restored, err := Open(ctx, restoredPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	want := []CollectionInfo{{Name: "archive", Metric: MetricCosine, Dimension: 2, RecordCount: 2}, {Name: "empty", Metric: MetricCosine, Dimension: 3}}
	if infos, err := restored.ListCollections(ctx); err != nil || !reflect.DeepEqual(infos, want) {
		t.Fatalf("restored collections: %+v, %v", infos, err)
	}
	if fields, err := restored.ListMetadataIndexes(ctx); err != nil || !reflect.DeepEqual(fields, []string{"year"}) {
		t.Fatalf("restored indexes: %v, %v", fields, err)
	}
	options := SearchOptions{Filter: json.RawMessage(`{"field":"year","gt":2024}`)}
	matches, err := restored.SearchWithOptions(ctx, "archive", record.Vector, 5, options)
	if err != nil || len(matches) != 1 || matches[0].ID != record.ID || string(matches[0].Metadata) != string(record.Metadata) {
		t.Fatalf("restored indexed search: %+v, %v", matches, err)
	}
	if record, err := restored.Get(ctx, "archive", "legacy"); err != nil || !reflect.DeepEqual(record.Vector, Vector{1, 0}) {
		t.Fatalf("restored legacy record: %+v, %v", record, err)
	}
	if err := Restore(ctx, filepath.Join(dir, "missing.db"), filepath.Join(dir, "bad.db")); err == nil {
		t.Fatal("restored a missing backup")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed restore published a file: %v", err)
	}
	if _, err := restored.conn.ExecContext(ctx, `PRAGMA user_version = 999`); err != nil {
		t.Fatal(err)
	}
	if future, err := Open(ctx, restoredPath); err == nil {
		future.Close()
		t.Fatal("opened a newer schema")
	}
}

func TestIndexedMetadataPredicates(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "filters.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.CreateCollection(ctx, "docs", 2); err != nil {
		t.Fatal(err)
	}
	input := `{"id":"a","vector":[1,0],"metadata":{"category":"docs","value":9007199254740993,"flag":null}}
{"id":"b","vector":[1,0],"metadata":{"category":"docs","value":9007199254740992,"flag":[]}}
{"id":"c","vector":[1,0],"metadata":{"category":"help","value":1e1000000000000000000}}
{"id":"d","vector":[1,0],"metadata":{"category":"docs","value":-1.201}}
{"id":"e","vector":[1,0],"metadata":{"category":"docs","value":-1.2}}
{"id":"f","vector":[1,0],"metadata":{"category":"docs","value":"9007199254740993"}}
{"id":"g","vector":[1,0],"metadata":[1,2]}`
	if _, err := db.ImportJSONL(ctx, "docs", strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		filter string
		ids    string
	}{
		{`{"and":[{"field":"category","in":["docs","help"]},{"field":"value","gt":9007199254740992}]}`, "ac"},
		{`{"or":[{"field":"flag","eq":null},{"field":"value","lt":-1.2}]}`, "ad"},
		{`{"and":[{"field":"value","gte":-1.2},{"field":"value","lte":-1.2}]}`, "e"},
		{`{"not":{"field":"flag","exists":false}}`, "ab"},
		{`{"not":{"field":"value","gte":9007199254740992}}`, "defg"},
		{`{"field":"category","in":[]}`, ""},
	}
	checkCases := func() {
		t.Helper()
		for _, tc := range cases {
			matches, err := db.SearchWithOptions(ctx, "docs", Vector{1, 0}, 10, SearchOptions{Filter: json.RawMessage(tc.filter)})
			var ids strings.Builder
			for _, match := range matches {
				ids.WriteString(match.ID)
			}
			if err != nil || ids.String() != tc.ids {
				t.Errorf("%s: got %q, %v, want %q", tc.filter, ids.String(), err, tc.ids)
			}
		}
	}
	checkCases()
	for _, field := range []string{"value", "category", ""} {
		if err := db.CreateMetadataIndex(ctx, field); err != nil {
			t.Fatal(err)
		}
	}
	checkCases()
	condition, args, err := compileSearchFilter(SearchOptions{Filter: json.RawMessage(`{"field":"value","gte":9007199254740993}`)})
	if err != nil {
		t.Fatal(err)
	}
	var id, parent, unused int
	var plan string
	if err := db.conn.QueryRowContext(ctx, `EXPLAIN QUERY PLAN SELECT vector FROM records WHERE collection = ?`+condition, append([]any{"docs"}, args...)...).Scan(&id, &parent, &unused, &plan); err != nil || !strings.Contains(plan, "USING INDEX tinyvec_metadata_") || !strings.Contains(plan, "<expr>>?") {
		t.Fatalf("expected an index range scan, got %q, %v", plan, err)
	}
	if err := db.Upsert(ctx, "docs", Record{ID: "a", Vector: Vector{1, 0}, Metadata: json.RawMessage(`{"value":1}`)}); err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(ctx, "docs", "c"); err != nil {
		t.Fatal(err)
	}
	matches, err := db.SearchWithOptions(ctx, "docs", Vector{1, 0}, 5, SearchOptions{Filter: json.RawMessage(`{"field":"value","gte":9007199254740993}`)})
	if err != nil || len(matches) != 0 {
		t.Fatalf("index contains stale entries: %+v, %v", matches, err)
	}
	if err := db.DropMetadataIndex(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if fields, err := db.ListMetadataIndexes(ctx); err != nil || !reflect.DeepEqual(fields, []string{"category", "value"}) {
		t.Fatalf("indexed fields: %v, %v", fields, err)
	}
	for _, invalid := range []string{`null`, `{"and":[]}`, `{"field":"value","gt":"1"}`, `{"field":"value","exists":null}`, `{"field":"value","in":[{}]}`} {
		if _, err := db.SearchWithOptions(ctx, "docs", Vector{1, 0}, 5, SearchOptions{Filter: json.RawMessage(invalid)}); err == nil {
			t.Errorf("accepted invalid filter %s", invalid)
		}
	}
}
