# TinyVec

TinyVec is a local vector database written in Go for learning and experimentation. It stores embeddings in SQLite and supports exact, indexed, keyword, and hybrid search.

## Quick start

Install Go 1.23 or later, then run these commands from a fresh checkout.

```sh
go build -o tinyvec ./cmd/tinyvec
./tinyvec -db demo.db create directions 3
./tinyvec -db demo.db import directions examples/vectors.jsonl
./tinyvec -db demo.db search directions 2 '[1,0,0]'
```

The import prints `3`. The search returns `east` with a score of `1` and `northeast` with a score of about `0.7071`. Each command opens the same database file, so you can run the search again after restarting your terminal.

## Dashboard and documentation

Run `./tinyvec -db demo.db serve` and open `http://127.0.0.1:8080` to inspect collections, browse records, and run searches. The dashboard is embedded in the CLI binary and reads from the existing database.

- [Fieldnotes tutorial](docs/tutorial.md) covers sample data, search modes, and IVF comparisons in the dashboard.
- [CLI reference](docs/cli.md) lists command syntax and options.
- [Go API guide](docs/go.md) includes an example and a method index.
- [Operations](docs/operations.md) covers schema upgrades, backups, and IVF maintenance.

## System design

![Hand-drawn TinyVec architecture showing the React dashboard, CLI, and Go callers above the shared Go engine. Read and write paths connect the engine to a local SQLite database in WAL mode.](docs/images/architecture.png)

The React dashboard sends read-only requests over localhost. The CLI and Go API use the same engine for queries and writes. SQLite stores collections, embeddings, and indexes in one database file. WAL lets readers keep a consistent snapshot while a writer commits. Indexed searches score new and updated vectors from a pending set until the next IVF rebuild.

[Editable Excalidraw diagram](docs/images/architecture.excalidraw)

## Records and queries

Each collection has a fixed vector dimension and distance metric. The default is `cosine`. Pass `dot` or `euclidean` as the final argument to `create` to select another metric. Existing collections retain cosine. Search ranks higher scores first. The score is cosine similarity, the dot product, or negative Euclidean distance, respectively. `info` reports the collection's metric.

Record IDs are unique within a collection. Records can carry any valid JSON as metadata and an optional `text` string for keyword search. Upserting an existing ID replaces all its record fields.

```sh
./tinyvec -db demo.db upsert directions '{"id":"north","vector":[0,1,0],"metadata":{"label":"North"}}'
./tinyvec -db demo.db get directions north
./tinyvec -db demo.db delete directions north
```

`import` reads one JSON record per nonblank line. Pass `-` as the filename to read from stdin. If any line fails, the entire import rolls back. The count includes repeated IDs when they occur in the input.

By default, `search` scores every record in the collection and returns up to `k` matches with IDs, scores, and metadata. Ties are sorted by ID. Vectors must have the collection's dimension and contain only finite numbers. Cosine also requires a nonzero vector. Both `k` and collection dimensions must be positive.

Use `--where` to restrict which records are scored. Every field in the filter object must match a top-level metadata field. Filter values can be strings, numbers, booleans, or `null`. Numbers compare by numeric value, and a `null` filter matches only an explicit JSON `null`. An empty filter matches all records.

```sh
./tinyvec -db demo.db search directions 2 '[1,0,0]' --where '{"label":"Northeast"}'
```

Use `--filter` for expressions. A comparison contains `field` and one operator. `eq` matches a scalar, `in` takes a list of scalars, `lt`/`lte`/`gt`/`gte` compare numbers without rounding, and `exists` takes a boolean. An explicit `null` or a compound value counts as present for `exists`. `and` and `or` take arrays of expressions, and `not` takes one expression. If you pass both `--where` and `--filter`, both must match.

```sh
./tinyvec -db demo.db search directions 2 '[1,0,0]' --filter '{"and":[{"field":"label","in":["East","Northeast"]},{"not":{"field":"archived","eq":true}}]}'
```

Create indexes for top-level metadata fields you filter on frequently. An index covers that field across all collections, and SQLite maintains it as records change. Filtered search can use the index to select candidate records before reading their vectors.

```sh
./tinyvec -db demo.db index-create label
./tinyvec -db demo.db indexes
./tinyvec -db demo.db index-drop label
```

### Batch operations

Batch upserts and deletes run atomically. The last upsert wins when an ID repeats. Repeated delete IDs are ignored, and a missing ID rolls back the batch. Batch fetch and search return results in request order from one database snapshot. A batch fetch with any missing ID returns an error.

```sh
./tinyvec -db demo.db upsert-batch directions '[{"id":"south","vector":[0,-1,0],"text":"Due south"}]'
./tinyvec -db demo.db get-batch directions '["south","east"]'
./tinyvec -db demo.db search-batch directions 2 '[[1,0,0],[0,-1,0]]'
./tinyvec -db demo.db delete-batch directions '["south"]'
```

### Persistent vector index

The IVF index groups vectors into clusters stored in SQLite. `search-indexed` takes a probe count and scores candidates from the closest clusters with the collection's exact metric. Searching more clusters can improve recall. Probing every cluster produces the exact filtered results. Dot-product collections route through Euclidean clusters and rank candidates by dot product.

```sh
./tinyvec -db demo.db vector-index-build directions 2
./tinyvec -db demo.db vector-index-info directions
./tinyvec -db demo.db search-indexed directions 2 '[1,0,0]' 1
./tinyvec -db demo.db vector-index-drop directions
```

Builds accept 1 to 256 clusters and require at least one record. TinyVec searches newly inserted and changed vectors immediately in a pending set. Rebuilding reassigns those records to clusters. Deletions take effect when committed. A search with a small probe count can return fewer than `k` matching records, especially with a selective filter.

### Keyword and hybrid search

SQLite FTS5 indexes each record's `text`. Keyword queries use BM25 and accept FTS5 syntax, including quoted phrases. Hybrid queries combine keyword and exact vector rankings using reciprocal rank fusion over the top 50 candidates from each branch, or `k` per branch when `k` is higher. Both branches use the same metadata filters.

```sh
./tinyvec -db demo.db upsert directions '{"id":"east","vector":[1,0,0],"metadata":{"label":"East"},"text":"Due east along the horizon"}'
./tinyvec -db demo.db search-text directions 2 '"due east"'
./tinyvec -db demo.db search-hybrid directions 2 '[1,0,0]' 'horizon'
```

## Manage and export collections

TinyVec automatically upgrades older databases, including unversioned databases, when opening them. It rejects databases with a newer schema version.

`collections` lists collections by name. `info` describes a single collection. Both report the name, dimension, metric, and record count as JSON.

```sh
./tinyvec -db demo.db collections
./tinyvec -db demo.db info directions
```

`rename` moves a collection and its records to a new name in one transaction. `drop` removes the collection and every record in it.

```sh
./tinyvec -db demo.db rename directions compass
./tinyvec -db demo.db rename compass directions
./tinyvec -db demo.db create scratch 3
./tinyvec -db demo.db drop scratch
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

## Back up and restore

`backup` takes a consistent SQLite snapshot that includes collection metrics, records, and indexes. `restore` checks the snapshot and writes it to a new database file. Both commands require a new destination path.

```sh
./tinyvec -db demo.db backup demo-backup.db
./tinyvec -db restored.db restore demo-backup.db
./tinyvec -db restored.db collections
```

## Go package

Import `github.com/Hrithik0112/TinyVec` and call `tinyvec.Open(ctx, path)` for direct access to the same engine. The database supports `CreateCollection`, `RenameCollection`, `DropCollection`, `ListCollections`, and `CollectionInfo` for collection management. Use `SearchWithOptions` with `SearchOptions.Where` for equality filters or `SearchOptions.Filter` for a JSON expression. Manage indexes with `CreateMetadataIndex`, `ListMetadataIndexes`, and `DropMetadataIndex`. Use `db.Backup(ctx, destination)` and `tinyvec.Restore(ctx, source, destination)` to copy a whole database. Call `Close` when you are done.

Records can be accessed with `Upsert`, `Get`, `Delete`, and `ListRecords`. Use `ImportJSONL` and `ExportJSONL` for collection-level transfers.

Use `UpsertBatch`, `DeleteBatch`, `GetBatch`, and `SearchBatch` for batches. Use `CreateCollectionWithMetric` to select a metric. The persistent index exposes `BuildVectorIndex`, `VectorIndexInfo`, `SearchIndexed`, and `DropVectorIndex`. Use `SearchText` and `SearchHybrid` for text queries. Search methods accept the same `SearchOptions` wherever filtering is supported.

SQLite runs in WAL mode with one writer connection and up to four reader connections per open database handle. Readers can keep a consistent snapshot while a writer commits. New read transactions see committed changes.

### Approximate search

For repeated unfiltered cosine queries, call `db.BuildApproxIndex(ctx, collection)` and then `index.Search(ctx, query, k)`. This opt-in Go API scans an in-memory snapshot of signed 8-bit vectors and returns approximate cosine scores. Build a new snapshot to include later writes.

## Search benchmarks

Search scans the collection and retains only the top `k` matches while it runs. For `n` records of dimension `d`, scoring takes `O(n × d)` work, and maintaining the top matches takes up to `O(n log k)` work when `k` is greater than one.

`BenchmarkSearch` measures exact top-10 queries across ten combinations of up to 50,000 records and 1,536 dimensions. `BenchmarkApproxIndex` measures build time, query latency, and index payload size for 50,000 records at 384 dimensions. It reports recall at 10 against exact search across eight deterministic synthetic queries. The payload size excludes Go container overhead and spare capacity. Both benchmarks exclude dataset generation and import from the reported timings.

`BenchmarkIVFSearch` compares exact and IVF query latency and recall@10 on filtered and unfiltered queries over the same clustered dataset. `BenchmarkMixedReadWrite` compares the WAL read pool with a single serialized connection using two exact searches and one batch write per iteration.

```sh
go test ./...
go test -run '^$' -bench BenchmarkSearch -benchmem -benchtime=10x
go test -run '^$' -bench BenchmarkApproxIndex -benchmem -benchtime=10x
go test -run '^$' -bench 'BenchmarkIVFSearch|BenchmarkMixedReadWrite' -benchmem -benchtime=10x
```
