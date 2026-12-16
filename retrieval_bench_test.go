package tinyvec

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
)

func BenchmarkIVFSearch(b *testing.B) {
	ctx := context.Background()
	db, _, queries := benchmarkRetrievalDB(b, 10000, 128)
	if err := db.BuildVectorIndex(ctx, "vectors", 16); err != nil {
		b.Fatal(err)
	}
	for _, scenario := range []struct {
		name    string
		options SearchOptions
	}{
		{name: "all"},
		{name: "filtered", options: SearchOptions{Where: map[string]json.RawMessage{"visible": json.RawMessage(`true`)}}},
	} {
		b.Run(scenario.name, func(b *testing.B) {
			const k, probes = 10, 4
			hits := 0
			for _, query := range queries {
				exact, err := db.SearchWithOptions(ctx, "vectors", query, k, scenario.options)
				if err != nil || len(exact) != k {
					b.Fatalf("exact search returned %d matches, %v", len(exact), err)
				}
				indexed, err := db.SearchIndexed(ctx, "vectors", query, k, probes, scenario.options)
				if err != nil {
					b.Fatal(err)
				}
				for _, result := range indexed {
					for _, expected := range exact {
						if result.ID == expected.ID {
							hits++
						}
					}
				}
			}
			b.Run("exact", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, err := db.SearchWithOptions(ctx, "vectors", queries[i%len(queries)], k, scenario.options); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("ivf", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, err := db.SearchIndexed(ctx, "vectors", queries[i%len(queries)], k, probes, scenario.options); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(hits)/float64(k*len(queries)), "recall@10")
			})
		})
	}
}

func BenchmarkMixedReadWrite(b *testing.B) {
	ctx := context.Background()
	for _, mode := range []string{"serialized", "wal_pool"} {
		b.Run(mode, func(b *testing.B) {
			db, records, queries := benchmarkRetrievalDB(b, 3000, 128)
			if mode == "serialized" {
				if err := db.read.Close(); err != nil {
					b.Fatal(err)
				}
				db.read = db.conn
				var journal string
				if err := db.conn.QueryRow(`PRAGMA journal_mode = DELETE`).Scan(&journal); err != nil || journal != "delete" {
					b.Fatalf("journal mode = %q, %v", journal, err)
				}
			}
			changed := append([]Record(nil), records[:32]...)
			for i := range changed {
				changed[i].Metadata = json.RawMessage(`{"visible":false,"updated":true}`)
			}
			batches := [][]Record{changed, records[:32]}
			done := make(chan error, 3)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				query := queries[i%len(queries)]
				batch := batches[i%len(batches)]
				for range 2 {
					go func() {
						_, err := db.Search(ctx, "vectors", query, 10)
						done <- err
					}()
				}
				go func() { done <- db.UpsertBatch(ctx, "vectors", batch) }()
				var batchErr error
				for range 3 {
					if err := <-done; err != nil {
						batchErr = err
					}
				}
				if batchErr != nil {
					b.Fatal(batchErr)
				}
			}
		})
	}
}

func benchmarkRetrievalDB(b *testing.B, size, dimension int) (*DB, []Record, []Vector) {
	b.Helper()
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(b.TempDir(), "retrieval.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	if err := db.CreateCollection(ctx, "vectors", dimension); err != nil {
		b.Fatal(err)
	}
	if err := db.CreateMetadataIndex(ctx, "visible"); err != nil {
		b.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(3, 7))
	makeVector := func(cluster int) Vector {
		v := make(Vector, dimension)
		for i := range v {
			v[i] = rng.Float32()*0.2 - 0.1
		}
		v[cluster] += 1
		return v
	}
	records := make([]Record, size)
	for i := range records {
		metadata := json.RawMessage(`{"visible":false}`)
		if (i/8)%2 == 0 {
			metadata = json.RawMessage(`{"visible":true}`)
		}
		records[i] = Record{ID: fmt.Sprint(i), Vector: makeVector(i % 8), Metadata: metadata}
	}
	if err := db.UpsertBatch(ctx, "vectors", records); err != nil {
		b.Fatal(err)
	}
	queries := make([]Vector, 16)
	for i := range queries {
		queries[i] = makeVector(i % 8)
	}
	return db, records, queries
}
