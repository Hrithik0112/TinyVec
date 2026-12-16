package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"

	"github.com/Hrithik0112/TinyVec"
)

const usage = `Usage: tinyvec [-db path] <command>

Commands:
  create <collection> <dimension> [metric]      Create a collection (cosine, dot, euclidean)
  collections                                  List collections
  info <collection>                            Show dimension and record count
  rename <collection> <new-name>                 Rename a collection
  drop <collection>                            Remove a collection and its records
  list <collection> [--limit <n>] [--after <id>]   List record IDs and metadata
  upsert <collection> <record-json>             Insert or replace a record
  get <collection> <id>                         Read a record
  delete <collection> <id>                      Delete a record
  upsert-batch <collection> <records-json>       Upsert an array atomically
  get-batch <collection> <ids-json>              Fetch an array of IDs in order
  delete-batch <collection> <ids-json>           Delete an array of IDs atomically
  import <collection> <file|->                   Import JSONL (use - for stdin)
  export <collection>                           Export JSONL to stdout
  index-create <field>                          Index a metadata field
  index-drop <field>                            Remove a metadata index
  indexes                                      List indexed metadata fields
  vector-index-build <collection> <clusters>    Build or rebuild a persistent IVF index
  vector-index-info <collection>                Show clusters and pending writes
  vector-index-drop <collection>                Remove a persistent IVF index
  backup <new-file>                             Back up the entire database
  restore <backup-file>                         Restore into the new -db file
  serve [--port <port>]                         Browse an existing database on localhost
  search <collection> <k> <vector-json> [--where <object-json>] [--filter <expression-json>]
                                               Find the top k matches
  search-batch <collection> <k> <vectors-json>   Query multiple vectors in order
  search-indexed <collection> <k> <vector-json> <probes>
                                               Search selected IVF clusters and pending writes
  search-text <collection> <k> <fts-query>       Search record text with BM25
  search-hybrid <collection> <k> <vector-json> <fts-query>
                                               Combine vector and keyword rankings

All search commands accept trailing --where and --filter options.

The default database path is tinyvec.db.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "tinyvec:", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("tinyvec", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("db", "tinyvec.db", "database path")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprint(stdout, usage)
		return err
	} else if err != nil {
		return err
	}
	args = flags.Args()
	if len(args) == 0 || (len(args) == 1 && args[0] == "help") {
		_, err := fmt.Fprint(stdout, usage)
		return err
	}
	if args[0] == "restore" {
		if len(args) != 2 {
			return errors.New("restore requires a backup file. Run tinyvec --help")
		}
		return tinyvec.Restore(ctx, args[1], *path)
	}
	if args[0] == "serve" {
		return serveDashboard(ctx, *path, args[1:], stdout)
	}
	command, err := parseCommand(args[0], args[1:], stdin, stdout)
	if err != nil {
		return err
	}
	if args[0] != "create" {
		if _, err := os.Stat(*path); err != nil {
			return fmt.Errorf("open database: %w", err)
		}
	}
	db, err := tinyvec.Open(ctx, *path)
	if err != nil {
		return err
	}
	defer db.Close()
	return command(ctx, db)
}

type operation func(context.Context, *tinyvec.DB) error

func parseCommand(name string, args []string, stdin io.Reader, stdout io.Writer) (operation, error) {
	if name == "list" {
		return parseListCommand(args, stdout)
	}
	var argCount int
	switch name {
	case "collections", "indexes":
		argCount = 0
	case "info", "export", "drop", "index-create", "index-drop", "backup", "vector-index-drop", "vector-index-info":
		argCount = 1
	case "upsert", "get", "delete", "import", "rename", "upsert-batch", "get-batch", "delete-batch", "vector-index-build":
		argCount = 2
	case "create":
		argCount = 2
		if len(args) == 3 {
			argCount = 3
		}
	case "search", "search-batch", "search-indexed", "search-text", "search-hybrid":
		return parseSearchCommand(name, args, stdout)
	default:
		return nil, fmt.Errorf("unknown command %q. Run tinyvec --help", name)
	}
	if len(args) != argCount {
		return nil, fmt.Errorf("invalid arguments for %q. Run tinyvec --help", name)
	}
	encoder := json.NewEncoder(stdout)
	if name == "collections" {
		return func(ctx context.Context, db *tinyvec.DB) error {
			collections, err := db.ListCollections(ctx)
			if err != nil {
				return err
			}
			return encoder.Encode(collections)
		}, nil
	}
	if name == "indexes" {
		return func(ctx context.Context, db *tinyvec.DB) error {
			indexes, err := db.ListMetadataIndexes(ctx)
			if err != nil {
				return err
			}
			return encoder.Encode(indexes)
		}, nil
	}
	collection := args[0]
	switch name {
	case "create":
		dimension, err := strconv.Atoi(args[1])
		if err != nil || dimension <= 0 {
			return nil, errors.New("dimension must be a positive integer")
		}
		metric := tinyvec.MetricCosine
		if len(args) == 3 {
			metric = tinyvec.Metric(args[2])
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.CreateCollectionWithMetric(ctx, collection, dimension, metric)
		}, nil
	case "rename":
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.RenameCollection(ctx, collection, args[1])
		}, nil
	case "drop":
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.DropCollection(ctx, collection)
		}, nil
	case "index-create":
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.CreateMetadataIndex(ctx, args[0])
		}, nil
	case "index-drop":
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.DropMetadataIndex(ctx, args[0])
		}, nil
	case "vector-index-build":
		clusters, err := strconv.Atoi(args[1])
		if err != nil || clusters <= 0 {
			return nil, errors.New("clusters must be a positive integer")
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.BuildVectorIndex(ctx, collection, clusters)
		}, nil
	case "vector-index-drop":
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.DropVectorIndex(ctx, collection)
		}, nil
	case "vector-index-info":
		return func(ctx context.Context, db *tinyvec.DB) error {
			info, err := db.VectorIndexInfo(ctx, collection)
			if err != nil {
				return err
			}
			return encoder.Encode(info)
		}, nil
	case "backup":
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.Backup(ctx, args[0])
		}, nil
	case "info":
		return func(ctx context.Context, db *tinyvec.DB) error {
			info, err := db.CollectionInfo(ctx, collection)
			if err != nil {
				return err
			}
			return encoder.Encode(info)
		}, nil
	case "upsert":
		var record tinyvec.Record
		if err := json.Unmarshal([]byte(args[1]), &record); err != nil {
			return nil, fmt.Errorf("invalid record JSON: %w", err)
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.Upsert(ctx, collection, record)
		}, nil
	case "get":
		return func(ctx context.Context, db *tinyvec.DB) error {
			record, err := db.Get(ctx, collection, args[1])
			if err != nil {
				return err
			}
			return encoder.Encode(record)
		}, nil
	case "delete":
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.Delete(ctx, collection, args[1])
		}, nil
	case "upsert-batch":
		records, err := decodeArray[tinyvec.Record](args[1])
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.UpsertBatch(ctx, collection, records)
		}, nil
	case "get-batch", "delete-batch":
		ids, err := decodeArray[string](args[1])
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			if name == "delete-batch" {
				return db.DeleteBatch(ctx, collection, ids)
			}
			records, err := db.GetBatch(ctx, collection, ids)
			if err != nil {
				return err
			}
			return encoder.Encode(records)
		}, nil
	case "import":
		argument := args[1]
		return func(ctx context.Context, db *tinyvec.DB) error {
			source := stdin
			if argument != "-" {
				file, err := os.Open(argument)
				if err != nil {
					return err
				}
				defer file.Close()
				source = file
			}
			count, err := db.ImportJSONL(ctx, collection, source)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, count)
			return err
		}, nil
	case "export":
		return func(ctx context.Context, db *tinyvec.DB) error {
			_, err := db.ExportJSONL(ctx, collection, stdout)
			return err
		}, nil
	default:
		return nil, fmt.Errorf("unknown command %q. Run tinyvec --help", name)
	}
}

func decodeArray[T any](raw string) ([]T, error) {
	var result []T
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, fmt.Errorf("invalid JSON array: %w", err)
	}
	if result == nil {
		return nil, errors.New("expected a JSON array")
	}
	return result, nil
}

func parseSearchCommand(name string, args []string, stdout io.Writer) (operation, error) {
	positional := 3
	if name == "search-indexed" || name == "search-hybrid" {
		positional = 4
	}
	if len(args) < positional {
		return nil, fmt.Errorf("invalid arguments for %q. Run tinyvec --help", name)
	}
	collection := args[0]
	k, err := strconv.Atoi(args[1])
	if err != nil || k <= 0 {
		return nil, errors.New("k must be a positive integer")
	}
	options, err := parseSearchOptions(args[positional:])
	if err != nil {
		return nil, err
	}
	encoder := json.NewEncoder(stdout)
	if name == "search-batch" {
		vectors, err := decodeArray[tinyvec.Vector](args[2])
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			matches, err := db.SearchBatch(ctx, collection, vectors, k, options)
			if err != nil {
				return err
			}
			return encoder.Encode(matches)
		}, nil
	}
	var query string
	var vector tinyvec.Vector
	if name == "search-text" {
		query = args[2]
	} else if err := json.Unmarshal([]byte(args[2]), &vector); err != nil {
		return nil, fmt.Errorf("invalid vector JSON: %w", err)
	}
	var probes int
	if name == "search-indexed" {
		probes, err = strconv.Atoi(args[3])
		if err != nil || probes <= 0 {
			return nil, errors.New("probes must be a positive integer")
		}
	} else if name == "search-hybrid" {
		query = args[3]
	}
	return func(ctx context.Context, db *tinyvec.DB) error {
		var matches []tinyvec.Match
		var err error
		switch name {
		case "search-indexed":
			matches, err = db.SearchIndexed(ctx, collection, vector, k, probes, options)
		case "search-text":
			matches, err = db.SearchText(ctx, collection, query, k, options)
		case "search-hybrid":
			matches, err = db.SearchHybrid(ctx, collection, query, vector, k, options)
		default:
			matches, err = db.SearchWithOptions(ctx, collection, vector, k, options)
		}
		if err != nil {
			return err
		}
		return encoder.Encode(matches)
	}, nil
}

func parseSearchOptions(flags []string) (tinyvec.SearchOptions, error) {
	var options tinyvec.SearchOptions
	for ; len(flags) > 0; flags = flags[2:] {
		if len(flags) < 2 {
			return options, fmt.Errorf("missing value for %q", flags[0])
		}
		switch flags[0] {
		case "--where":
			if options.Where != nil {
				return options, errors.New("--where can only be specified once")
			}
			if err := json.Unmarshal([]byte(flags[1]), &options.Where); err != nil {
				return options, fmt.Errorf("invalid --where JSON: %w", err)
			}
			if options.Where == nil {
				return options, errors.New("--where must be a JSON object")
			}
		case "--filter":
			if options.Filter != nil {
				return options, errors.New("--filter can only be specified once")
			}
			options.Filter = json.RawMessage(flags[1])
			if !json.Valid(options.Filter) {
				return options, errors.New("invalid --filter JSON")
			}
		default:
			return options, fmt.Errorf("unknown search option %q", flags[0])
		}
	}
	return options, nil
}

func parseListCommand(args []string, stdout io.Writer) (operation, error) {
	if len(args) == 0 {
		return nil, errors.New("list requires a collection. Run tinyvec --help")
	}
	flags := flag.NewFlagSet("list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	limit := flags.Int("limit", 50, "maximum number of records")
	after := flags.String("after", "", "start after this record ID")
	if err := flags.Parse(args[1:]); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 {
		return nil, errors.New("invalid arguments for list. Run tinyvec --help")
	}
	if *limit <= 0 {
		return nil, errors.New("limit must be positive")
	}
	collection := args[0]
	return func(ctx context.Context, db *tinyvec.DB) error {
		page, err := db.ListRecords(ctx, collection, *after, *limit)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(page)
	}, nil
}
