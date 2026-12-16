package tinyvec

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestBatchOperationsAndMetrics(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testCases := []struct {
		metric Metric
		first  string
		score  float64
	}{
		{MetricCosine, "near", 1},
		{MetricDot, "far", 5},
		{MetricEuclidean, "near", 0},
	}
	for _, tc := range testCases {
		name := string(tc.metric)
		if err := db.CreateCollectionWithMetric(ctx, name, 2, tc.metric); err != nil {
			t.Fatal(err)
		}
		records := []Record{{ID: "near", Vector: Vector{0, 1}}, {ID: "far", Vector: Vector{5, 1}}, {ID: "near", Vector: Vector{1, 0}}}
		if err := db.UpsertBatch(ctx, name, records); err != nil {
			t.Fatal(err)
		}
		if fetched, err := db.GetBatch(ctx, name, []string{"near", "far", "near"}); err != nil || !reflect.DeepEqual(fetched, []Record{records[2], records[1], records[2]}) {
			t.Fatalf("%s batch fetch = %+v, %v", name, fetched, err)
		}
		if err := db.UpsertBatch(ctx, name, []Record{{ID: "rolled-back", Vector: Vector{1, 1}}, {ID: "bad", Vector: Vector{1}}}); err == nil {
			t.Fatal("invalid batch upsert succeeded")
		}
		if _, err := db.Get(ctx, name, "rolled-back"); !errors.Is(err, ErrRecordNotFound) {
			t.Fatalf("batch upsert left a record: %v", err)
		}
		if err := db.DeleteBatch(ctx, name, []string{"near", "missing"}); !errors.Is(err, ErrRecordNotFound) {
			t.Fatalf("invalid batch delete = %v", err)
		}
		results, err := db.SearchBatch(ctx, name, []Vector{{1, 0}, {5, 1}}, 1, SearchOptions{})
		if err != nil || len(results) != 2 || len(results[0]) != 1 || results[0][0].ID != tc.first || results[0][0].Score != tc.score || results[1][0].ID != "far" {
			t.Fatalf("%s batch search = %+v, %v", name, results, err)
		}
		if err := db.DeleteBatch(ctx, name, []string{"far", "far"}); err != nil {
			t.Fatal(err)
		}
		zeroErr := db.Upsert(ctx, name, Record{ID: "zero", Vector: Vector{0, 0}})
		if (zeroErr == nil) != (tc.metric != MetricCosine) {
			t.Fatalf("%s accepted/rejected zero unexpectedly: %v", name, zeroErr)
		}
	}
}

func TestPersistentIndexAndTextLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "retrieval.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.CreateCollectionWithMetric(ctx, "docs", 2, MetricEuclidean); err != nil {
		t.Fatal(err)
	}
	wantText := "database export"
	allowed := json.RawMessage(`{"visible":true}`)
	if err := db.UpsertBatch(ctx, "docs", []Record{
		{ID: "a", Vector: Vector{0, 0}, Text: "network timeout", Metadata: allowed},
		{ID: "b", Vector: Vector{1, 0}, Text: wantText, Metadata: allowed},
		{ID: "y", Vector: Vector{90, 0}, Text: "database network"},
		{ID: "z", Vector: Vector{100, 0}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.BuildVectorIndex(ctx, "docs", 2); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := Vector{0, 0}
	if matches, err := db.SearchIndexed(ctx, "docs", query, 10, 1, SearchOptions{}); err != nil || len(matches) != 2 || matches[0].ID != "a" || matches[1].ID != "b" {
		t.Fatalf("one probe should skip the distant cluster: %+v, %v", matches, err)
	}
	if err := db.Upsert(ctx, "docs", Record{ID: "z", Vector: query, Text: "restored keyword", Metadata: allowed}); err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(ctx, "docs", "a"); err != nil {
		t.Fatal(err)
	}
	if err := db.RenameCollection(ctx, "docs", "renamed"); err != nil {
		t.Fatal(err)
	}
	options := SearchOptions{Filter: json.RawMessage(`{"field":"visible","eq":true}`)}
	if matches, err := db.SearchIndexed(ctx, "renamed", query, 10, 1, options); err != nil || len(matches) != 2 || matches[0].ID != "z" || matches[1].ID != "b" {
		t.Fatalf("indexed search after writes and rename: %+v, %v", matches, err)
	}
	all, err := db.SearchIndexed(ctx, "renamed", query, 10, 20, SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	exact, err := db.Search(ctx, "renamed", query, 10)
	if err != nil || !reflect.DeepEqual(all, exact) {
		t.Fatalf("all probes = %+v, exact = %+v, %v", all, exact, err)
	}
	if matches, err := db.SearchText(ctx, "renamed", "timeout", 5, SearchOptions{}); err != nil || len(matches) != 0 {
		t.Fatalf("deleted text matched: %+v, %v", matches, err)
	}
	if matches, err := db.SearchHybrid(ctx, "renamed", "database", query, 10, options); err != nil || len(matches) != 2 || matches[0].ID != "b" || matches[1].ID != "z" {
		t.Fatalf("hybrid = %+v, %v", matches, err)
	}
	snapshot := filepath.Join(dir, "snapshot.db")
	if err := db.Backup(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	restoredPath := filepath.Join(dir, "restored.db")
	if err := Restore(ctx, snapshot, restoredPath); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, restoredPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if matches, err := restored.SearchText(ctx, "renamed", `"restored keyword"`, 10, options); err != nil || len(matches) != 1 || matches[0].ID != "z" {
		t.Fatalf("restored text index = %+v, %v", matches, err)
	}
	if matches, err := restored.SearchIndexed(ctx, "renamed", query, 10, 20, SearchOptions{}); err != nil || !reflect.DeepEqual(matches, exact) {
		t.Fatalf("restored vector index = %+v, %v", matches, err)
	}
	if err := restored.BuildVectorIndex(ctx, "renamed", 2); err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := restored.read.QueryRowContext(ctx, `SELECT COUNT(*) FROM ann_pending`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending after rebuild = %d, %v", pending, err)
	}
	if err := restored.DropVectorIndex(ctx, "renamed"); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.SearchIndexed(ctx, "renamed", query, 1, 1, options); !errors.Is(err, ErrVectorIndexNotFound) {
		t.Fatalf("search after dropping index: %v", err)
	}
}

func TestReadersAndWriterOverlap(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "wal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.CreateCollection(ctx, "docs", 2); err != nil {
		t.Fatal(err)
	}
	if err := db.Upsert(ctx, "docs", Record{ID: "a", Vector: Vector{1, 0}}); err != nil {
		t.Fatal(err)
	}
	reader, err := db.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	if _, err := getRecord(ctx, reader, "docs", "a"); err != nil {
		t.Fatal(err)
	}
	writer, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(ctx, `UPDATE records SET vector = ? WHERE collection = 'docs' AND id = 'a'`, encodeVector(Vector{0, 1})); err != nil {
		t.Fatal(err)
	}
	if record, err := db.Get(ctx, "docs", "a"); err != nil || record.Vector[0] != 1 {
		t.Fatalf("read during uncommitted write: %+v, %v", record, err)
	}
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	if record, err := getRecord(ctx, reader, "docs", "a"); err != nil || record.Vector[0] != 1 {
		t.Fatalf("existing snapshot changed: %+v, %v", record, err)
	}
	if record, err := db.Get(ctx, "docs", "a"); err != nil || record.Vector[1] != 1 {
		t.Fatalf("fresh snapshot can't see commit: %+v, %v", record, err)
	}
}
