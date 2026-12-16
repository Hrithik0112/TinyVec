# TinyVec

TinyVec is a local vector database written in Go for learning and experimentation. It stores your embeddings in a SQLite file and ranks them by exact cosine similarity.

## Quick start

Install Go 1.23 or later, then run these commands from a fresh checkout.

```sh
go build -o tinyvec ./cmd/tinyvec
./tinyvec -db demo.db create directions 3
./tinyvec -db demo.db import directions examples/vectors.jsonl
./tinyvec -db demo.db search directions 2 '[1,0,0]'
```

The import prints `3`. The search returns `east` with a score of `1` and `northeast` with a score of about `0.7071`. Each command opens the same database file, so you can run the search again after restarting your terminal.

## Records and queries

Each collection has a fixed vector dimension. Record IDs are unique within a collection, and records can carry any valid JSON as metadata. Upserting an existing ID replaces its vector and metadata.

```sh
./tinyvec -db demo.db upsert directions '{"id":"north","vector":[0,1,0],"metadata":{"label":"North"}}'
./tinyvec -db demo.db get directions north
./tinyvec -db demo.db delete directions north
```

`import` reads one JSON record per nonblank line. Pass `-` as the filename to read from stdin. If any line fails, the entire import rolls back. The count includes repeated IDs when they occur in the input.

By default, `search` scores every record in the collection and returns up to `k` matches with their IDs, scores, and metadata. Higher scores rank first, and ties are sorted by ID. Vectors must have the collection's dimension, contain only finite numbers, and have at least one nonzero component. Both `k` and collection dimensions must be positive.

Use `--where` to restrict which records are scored. Every field in the filter object must match a top-level metadata field. Filter values can be strings, numbers, booleans, or `null`. Numbers compare by numeric value, and a `null` filter matches only an explicit JSON `null`. An empty filter matches all records.

```sh
./tinyvec -db demo.db search directions 2 '[1,0,0]' --where '{"label":"Northeast"}'
```

## Inspect and export collections

`collections` lists collections by name. `info` describes a single collection. Both report each collection's `name`, `dimension`, and `record_count` as JSON.

```sh
./tinyvec -db demo.db collections
./tinyvec -db demo.db info directions
```

`list` returns IDs and metadata in ascending ID order, with a default page size of 50. Pass the response's `next_after` value as `--after` to fetch the next page. The last page omits `next_after`. Each page reads the current database state.

```sh
./tinyvec -db demo.db list directions --limit 2
./tinyvec -db demo.db list directions --limit 2 --after northeast
```

`export` writes one record per line to stdout in ascending ID order. Create a destination collection with the same dimension before importing an export.

```sh
./tinyvec -db demo.db export directions > directions.jsonl
./tinyvec -db copy.db create directions 3
./tinyvec -db copy.db import directions directions.jsonl
```

## Go package

Import `github.com/Hrithik0112/TinyVec` and call `tinyvec.Open(ctx, path)` for direct access to the same engine. Use `CreateCollection`, `ListCollections`, and `CollectionInfo` to manage and inspect collections. The database also supports `Upsert`, `Get`, `Delete`, `ListRecords`, `ImportJSONL`, `ExportJSONL`, and `Search`. Use `SearchWithOptions` with `SearchOptions.Where` to pass metadata fields as `map[string]json.RawMessage`. Call `Close` when you are done.

### Approximate search

For repeated unfiltered queries, call `db.BuildApproxIndex(ctx, collection)` and then `index.Search(ctx, query, k)`. This opt-in Go API scans an in-memory snapshot of signed 8-bit vectors and returns approximate cosine scores. Build a new snapshot to include later writes. Use `db.Search` for exact scores or `db.SearchWithOptions` for metadata filtering.

## Search benchmarks

Search scans the collection and retains only the top `k` matches while it runs. For `n` records of dimension `d`, scoring takes `O(n × d)` work, and maintaining the top matches takes up to `O(n log k)` work when `k` is greater than one.

`BenchmarkSearch` measures exact top-10 queries across ten combinations of up to 50,000 records and 1,536 dimensions. `BenchmarkApproxIndex` measures build time, query latency, and index payload size for 50,000 records at 384 dimensions. It reports recall at 10 against exact search across eight deterministic synthetic queries. The payload size excludes Go container overhead and spare capacity. Both benchmarks exclude dataset generation and import from the reported timings.

```sh
go test ./...
go test -run '^$' -bench BenchmarkSearch -benchmem -benchtime=10x
go test -run '^$' -bench BenchmarkApproxIndex -benchmem -benchtime=10x
```
