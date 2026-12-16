# CLI reference

Use `tinyvec [-db path] <command>`. The default database path is `tinyvec.db`. Results are JSON unless the command writes JSONL, reports an import count, or starts the dashboard. Use `tinyvec --help` to see the available commands.

## Collections and records

| Command | Behavior |
| --- | --- |
| `create <collection> <dimension> [metric]` | Create a collection. Metrics are `cosine` (default), `dot`, and `euclidean`. |
| `collections` / `info <collection>` | Read collection names, dimensions, metrics, and record counts. |
| `rename <collection> <new-name>` / `drop <collection>` | Rename a collection or delete it with all its records. |
| `list <collection> [--limit <n>] [--after <id>]` | Page through IDs and metadata. Pass `next_after` back as `--after` to continue. |
| `upsert <collection> <record-json>` / `get <collection> <id>` / `delete <collection> <id>` | Write, read, or delete a record. A record contains `id`, `vector`, optional `metadata`, and optional searchable `text`. |
| `upsert-batch <collection> <records-json>` / `get-batch <collection> <ids-json>` / `delete-batch <collection> <ids-json>` | Accept a JSON array. Writes and deletes are atomic. Gets return records in request order. |
| `import <collection> <file>` / `export <collection>` | Transfer JSONL. Use `-` to import from stdin. Export writes to stdout in ID order. |

## Search and indexes

| Command | Behavior |
| --- | --- |
| `search <collection> <k> <vector-json>` | Exact vector search. |
| `search-batch <collection> <k> <vectors-json>` | Exact vector search for each vector in a JSON array against one snapshot. |
| `search-indexed <collection> <k> <vector-json> <probes>` | Probe IVF clusters and search pending writes. Requires a built index. |
| `search-text <collection> <k> <fts-query>` | BM25 keyword search with FTS5 query syntax. |
| `search-hybrid <collection> <k> <vector-json> <fts-query>` | Combine exact vector and keyword ranks. |
| `index-create <field>` / `index-drop <field>` / `indexes` | Manage top-level metadata field indexes across collections. |
| `vector-index-build <collection> <clusters>` / `vector-index-info <collection>` / `vector-index-drop <collection>` | Build, inspect, or remove a persistent IVF index. |

Every search command accepts trailing `--where '<object-json>'` and `--filter '<expression-json>'`. Equality fields combine with AND. Expressions support `eq`, `in`, `lt`, `lte`, `gt`, `gte`, `exists`, `and`, `or`, and `not`. If both flags are present, a record must satisfy both.

## Database and dashboard

| Command | Behavior |
| --- | --- |
| `backup <new-file>` | Copy the entire database to a new file. |
| `restore <backup-file>` | Validate and restore a backup to the new `-db` destination. |
| `serve [--port <port>]` | Browse and query an existing database on `127.0.0.1`. The default port is `8080`. Use `--port 0` to select a free port. |

See [operations](operations.md) for upgrade, backup, and restore details.
