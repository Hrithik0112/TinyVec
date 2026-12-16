# Explore TinyVec with the Fieldnotes dataset

This walkthrough uses eight short notes about TinyVec. Each record includes a three-dimensional vector, searchable text, and metadata with a category, title, and year. The vectors are hand-authored so the examples have predictable results.

## Build and load the dataset

From the repository root, use Go 1.23 or later to build the CLI. Run the commands against a new database file. If `fieldnotes.db` already exists, choose another filename throughout this walkthrough.

```sh
go build -o tinyvec ./cmd/tinyvec
./tinyvec -db fieldnotes.db create fieldnotes 3
./tinyvec -db fieldnotes.db import fieldnotes examples/fieldnotes.jsonl
./tinyvec -db fieldnotes.db info fieldnotes
```

Import prints `8`. The collection info shows eight records, three dimensions, and the `cosine` metric.

## Run exact, keyword, and hybrid queries

```sh
./tinyvec -db fieldnotes.db search fieldnotes 3 '[1,0,0]'
./tinyvec -db fieldnotes.db index-create category
./tinyvec -db fieldnotes.db search fieldnotes 3 '[1,0,0]' --where '{"category":"guide"}'
./tinyvec -db fieldnotes.db search-text fieldnotes 3 '"sqlite snapshot"'
./tinyvec -db fieldnotes.db search-hybrid fieldnotes 3 '[1,0,0]' 'BM25'
```

- Exact search returns `01-quickstart`, `02-metadata-filters`, and `03-distance-metrics` in that order.
- The equality filter keeps the first two results and replaces the reference note with `08-hybrid-ranking`, the next closest guide.
- The quoted keyword query returns `04-backup-restore`.
- Hybrid search puts `07-keyword-search` and `08-hybrid-ranking` in the top three because both mention BM25 and match the vector query.

## Compare IVF with exact search in the dashboard

Build a three-cluster index, then start the dashboard against the same database.

```sh
./tinyvec -db fieldnotes.db vector-index-build fieldnotes 3
./tinyvec -db fieldnotes.db serve
```

Open `http://127.0.0.1:8080` in your browser. Select **fieldnotes**, then follow these steps.

1. In **Search playground**, select **IVF**, enter `[1,0,0]`, and set **Top K** to `3`.
2. Set **Probes** to `1`, leave **Compare with exact search** enabled, and run the query. The dashboard shows both result lists, their overlap, and query times.
3. Change **Probes** to `3` and run it again. All three exact matches should also appear in the IVF results because the query checks every cluster. Timings on this tiny dataset are illustrative.
4. Open **Record browser**, set **Rows per page** to `5`, and click **Next** to see the final three records. Select a record ID to inspect its vector, text, and metadata.

## See pending writes

While the dashboard is running, use another terminal in the repository root to add one record through the CLI.

```sh
./tinyvec -db fieldnotes.db upsert fieldnotes '{"id":"09-pending-write","vector":[1,0,0],"text":"New vectors are searched while pending.","metadata":{"category":"guide"}}'
```

Use **Refresh collections** in the dashboard. The overview shows eight indexed records and one pending record. With **Top K** set to `3`, the new record appears in IVF results even before you rebuild the index. Re-run `vector-index-build fieldnotes 3` to move it into a cluster, then refresh to see nine indexed and zero pending records.

Press Ctrl+C in the terminal running `serve` to stop the dashboard. See [operations](operations.md) for backup and schema upgrades, and [CLI reference](cli.md) for command syntax.
