# Operations

## Open and upgrade a database

Regular CLI commands open the SQLite database in writable mode and upgrade older TinyVec schemas automatically. TinyVec rejects database versions newer than the binary supports. Start the dashboard with the database you want to inspect.

```sh
./tinyvec -db fieldnotes.db serve --port 8080
```

The dashboard binds to `127.0.0.1` and opens the database in read-only mode. Run `./tinyvec -db fieldnotes.db collections` with the current binary first if the dashboard reports an older schema. If the port is in use, choose another port or pass `--port 0` and open the address printed in the terminal.

## Build the dashboard frontend

The React source lives in `internal/dashboard/frontend`. After editing it, rebuild the embedded assets with Node.js 22 or later, then rebuild the Go binary.

```sh
npm --prefix internal/dashboard/frontend ci
npm --prefix internal/dashboard/frontend run build
go build -o tinyvec ./cmd/tinyvec
```

The repository includes the generated assets, so building or running the CLI normally only requires Go.

## Back up and restore

```sh
./tinyvec -db fieldnotes.db backup snapshot.db
./tinyvec -db restored.db restore snapshot.db
./tinyvec -db restored.db collections
```

Both operations require a new destination. Backups contain the database schema, collections, records, and indexes. Restore checks the database before publishing the new file. Use `backup` to capture a consistent snapshot while other CLI commands have the file open in WAL mode. Use `export` and `import` for a portable JSONL copy of a single collection.

## Inspect and rebuild IVF

```sh
./tinyvec -db fieldnotes.db vector-index-info fieldnotes
./tinyvec -db fieldnotes.db vector-index-build fieldnotes 3
```

Dashboard refresh reloads collection and index statistics. The pending count measures records awaiting assignment to a cluster. IVF queries search all pending records along with the selected clusters. A rebuild reassigns pending records, and probing all clusters lets you verify indexed results against exact search. Measure overlap and latency on representative queries before choosing a probe count.
