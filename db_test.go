package tinyvec_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Hrithik0112/TinyVec"
)

func openDB(t testing.TB, path string) *tinyvec.DB {
	t.Helper()
	db, err := tinyvec.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestSearchRankingAndPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "vectors #1?.db")
	db := openDB(t, path)
	if err := db.CreateCollection(ctx, "directions", 2); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateCollection(ctx, "other", 2); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateCollection(ctx, "directions", 3); !errors.Is(err, tinyvec.ErrCollectionExists) {
		t.Fatalf("duplicate collection: %v", err)
	}
	input := `{"id":"a-opposite","vector":[-1,0]}
{"id":"b-perpendicular","vector":[0,1]}
{"id":"c-east","vector":[2,0],"metadata":{"first":true}}
{"id":"d-east","vector":[1,0]}
{"id":"e-near","vector":[1,1]}`
	if count, err := db.ImportJSONL(ctx, "directions", strings.NewReader(input)); err != nil || count != 5 {
		t.Fatalf("import returned %d, %v", count, err)
	}
	foreign := tinyvec.Record{ID: "a-east", Vector: []float32{1, 0}}
	if err := db.Upsert(ctx, "other", foreign); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openDB(t, path)
	query := []float32{4, 0}
	matches, err := db.Search(ctx, "directions", query, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 || matches[0].ID != "c-east" || matches[1].ID != "d-east" || matches[0].Score != 1 ||
		string(matches[0].Metadata) != `{"first":true}` {
		t.Fatalf("unexpected top two: %+v", matches)
	}
	if err := db.Upsert(ctx, "directions", tinyvec.Record{ID: "c-east", Vector: []float32{2, 2}}); err != nil {
		t.Fatal(err)
	}
	modified, err := db.Get(ctx, "directions", "c-east")
	if err != nil || !reflect.DeepEqual(modified.Vector, tinyvec.Vector{2, 2}) || modified.Metadata != nil {
		t.Fatalf("unexpected overwritten record: %+v, %v", modified, err)
	}
	if err := db.Delete(ctx, "directions", "d-east"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(ctx, "directions", "d-east"); !errors.Is(err, tinyvec.ErrRecordNotFound) {
		t.Fatalf("get deleted record: %v", err)
	}
	matches, err = db.Search(ctx, "directions", query, 10)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{"c-east", "e-near", "b-perpendicular", "a-opposite"}
	wantScores := []float64{math.Sqrt(0.5), math.Sqrt(0.5), 0, -1}
	if len(matches) != len(wantIDs) {
		t.Fatalf("unexpected match count: %+v", matches)
	}
	for i, match := range matches {
		if match.ID != wantIDs[i] || math.Abs(match.Score-wantScores[i]) > 1e-12 {
			t.Errorf("match %d = %+v, want %q with score %v", i, match, wantIDs[i], wantScores[i])
		}
	}
}

func TestValidationAndImportRollback(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "vectors.db"))
	if err := db.CreateCollection(ctx, "vectors", 2); err != nil {
		t.Fatal(err)
	}
	query := []float32{1, 0}
	if matches, err := db.Search(ctx, "vectors", query, 2); err != nil || matches == nil || len(matches) != 0 {
		t.Fatalf("empty collection: %+v, %v", matches, err)
	}
	if _, err := db.Search(ctx, "vectors", query, 0); err == nil {
		t.Fatal("accepted k = 0")
	}
	if _, err := db.Search(ctx, "missing", query, 2); !errors.Is(err, tinyvec.ErrCollectionNotFound) {
		t.Fatalf("search missing collection: %v", err)
	}
	for _, invalid := range [][]float32{{1}, {0, 0}, {float32(math.NaN()), 1}, {float32(math.Inf(1)), 1}} {
		if err := db.Upsert(ctx, "vectors", tinyvec.Record{ID: "a", Vector: invalid}); err == nil {
			t.Errorf("accepted invalid record vector %v", invalid)
		}
		if _, err := db.Search(ctx, "vectors", invalid, 1); err == nil {
			t.Errorf("accepted invalid query vector %v", invalid)
		}
	}
	if err := db.Upsert(ctx, "vectors", tinyvec.Record{ID: "a", Vector: query, Metadata: []byte(`{`)}); err == nil {
		t.Fatal("accepted invalid metadata")
	}
	if err := db.Upsert(ctx, "vectors", tinyvec.Record{ID: "a", Vector: query}); err != nil {
		t.Fatal(err)
	}
	input := `{"id":"a","vector":[0,1]}
{"id":"b","vector":[1,1]}

{"id":"invalid","vector":[1,null]}`
	if count, err := db.ImportJSONL(ctx, "vectors", strings.NewReader(input)); count != 0 || err == nil || !strings.Contains(err.Error(), "line 4") {
		t.Fatalf("invalid import returned %d, %v", count, err)
	}
	if record, err := db.Get(ctx, "vectors", "a"); err != nil || !reflect.DeepEqual(record.Vector, tinyvec.Vector{1, 0}) {
		t.Fatalf("failed import changed an existing record: %+v, %v", record, err)
	}
	if _, err := db.Get(ctx, "vectors", "b"); !errors.Is(err, tinyvec.ErrRecordNotFound) {
		t.Fatalf("failed import left a new record: %v", err)
	}
}

func BenchmarkSearch(b *testing.B) {
	ctx := context.Background()
	for _, scenario := range []struct{ size, dimension int }{
		{100, 128}, {1000, 128}, {10000, 128},
		{1000, 384}, {10000, 384}, {50000, 384},
		{1000, 768}, {10000, 768},
		{1000, 1536}, {10000, 1536},
	} {
		size, dimension := scenario.size, scenario.dimension
		b.Run(fmt.Sprintf("%d_records/%d_dims", size, dimension), func(b *testing.B) {
			db, query := benchmarkCollection(b, size, dimension)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if matches, err := db.Search(ctx, "vectors", query, 10); err != nil || len(matches) != 10 {
					b.Fatalf("search returned %d matches, %v", len(matches), err)
				}
			}
		})
	}
}

func benchmarkCollection(b *testing.B, size, dimension int) (*tinyvec.DB, tinyvec.Vector) {
	b.Helper()
	ctx := context.Background()
	dir := b.TempDir()
	db := openDB(b, filepath.Join(dir, "bench.db"))
	if err := db.CreateCollection(ctx, "vectors", dimension); err != nil {
		b.Fatal(err)
	}
	input, err := os.Create(filepath.Join(dir, "vectors.jsonl"))
	if err != nil {
		b.Fatal(err)
	}
	defer input.Close()
	rng := rand.New(rand.NewPCG(1, 2))
	query := make(tinyvec.Vector, dimension)
	for j := range query {
		query[j] = 2*rng.Float32() - 1
	}
	vector := make(tinyvec.Vector, dimension)
	buffer := bufio.NewWriter(input)
	encoder := json.NewEncoder(buffer)
	for i := range size {
		for j := range vector {
			vector[j] = 2*rng.Float32() - 1
		}
		if err := encoder.Encode(tinyvec.Record{ID: fmt.Sprint(i), Vector: vector}); err != nil {
			b.Fatal(err)
		}
	}
	if err := buffer.Flush(); err != nil {
		b.Fatal(err)
	}
	if _, err := input.Seek(0, 0); err != nil {
		b.Fatal(err)
	}
	if count, err := db.ImportJSONL(ctx, "vectors", input); err != nil || count != size {
		b.Fatalf("import returned %d, %v", count, err)
	}
	return db, query
}

func BenchmarkApproxIndex(b *testing.B) {
	const size, dimension, k, queryCount = 50000, 384, 10, 8
	ctx := context.Background()
	db, _ := benchmarkCollection(b, size, dimension)

	b.Run("build", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := db.BuildApproxIndex(ctx, "vectors"); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("search", func(b *testing.B) {
		index, err := db.BuildApproxIndex(ctx, "vectors")
		if err != nil {
			b.Fatal(err)
		}
		rng := rand.New(rand.NewPCG(3, 4))
		queries := make([]tinyvec.Vector, queryCount)
		hits := 0
		for i := range queries {
			query := make(tinyvec.Vector, dimension)
			for j := range query {
				query[j] = 2*rng.Float32() - 1
			}
			queries[i] = query
			expected, err := db.Search(ctx, "vectors", query, k)
			if err != nil {
				b.Fatal(err)
			}
			actual, err := index.Search(ctx, query, k)
			if err != nil || len(actual) != k {
				b.Fatalf("approximate search returned %d matches, %v", len(actual), err)
			}
			exactIDs := make(map[string]bool, k)
			for _, match := range expected {
				exactIDs[match.ID] = true
			}
			for _, match := range actual {
				if exactIDs[match.ID] {
					hits++
				}
			}
		}

		b.ReportAllocs()
		payloadBytes := index.PayloadBytes()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := index.Search(ctx, queries[i%queryCount], k); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(hits)/float64(k*queryCount), "recall@10")
		b.ReportMetric(float64(payloadBytes), "payload_B")
	})
}
