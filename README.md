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

`search` scores every record in the collection and returns up to `k` matches with their IDs, scores, and metadata. Higher scores rank first, and ties are sorted by ID. Vectors must have the collection's dimension, contain only finite numbers, and have at least one nonzero component. Both `k` and collection dimensions must be positive.

## Go package

Import `github.com/Hrithik0112/TinyVec` and call `tinyvec.Open(ctx, path)` for direct access to the same engine. The returned database supports `CreateCollection`, `Upsert`, `Get`, `Delete`, `ImportJSONL`, and `Search`. Call `Close` when you are done.

Search scans the collection and retains only the top `k` matches while it runs. For `n` records of dimension `d`, scoring takes `O(n × d)` work, and maintaining the top matches takes up to `O(n log k)` work when `k` is greater than one.

```sh
go test ./...
go test -run '^$' -bench BenchmarkSearch -benchmem
```
