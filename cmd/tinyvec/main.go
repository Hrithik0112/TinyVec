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
  create <collection> <dimension>               Create a collection
  collections                                  List collections
  info <collection>                            Show dimension and record count
  rename <collection> <new-name>                 Rename a collection
  drop <collection>                            Remove a collection and its records
  list <collection> [--limit <n>] [--after <id>]   List record IDs and metadata
  upsert <collection> <record-json>             Insert or replace a record
  get <collection> <id>                         Read a record
  delete <collection> <id>                      Delete a record
  import <collection> <file|->                   Import JSONL (use - for stdin)
  export <collection>                           Export JSONL to stdout
  index-create <field>                          Index a metadata field
  index-drop <field>                            Remove a metadata index
  indexes                                      List indexed metadata fields
  backup <new-file>                             Back up the entire database
  restore <backup-file>                         Restore into the new -db file
  search <collection> <k> <vector-json> [--where <object-json>] [--filter <expression-json>]
                                               Find the top k matches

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
	case "info", "export", "drop", "index-create", "index-drop", "backup":
		argCount = 1
	case "create", "upsert", "get", "delete", "import", "rename":
		argCount = 2
	case "search":
		return parseSearchCommand(args, stdout)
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
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.CreateCollection(ctx, collection, dimension)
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

func parseSearchCommand(args []string, stdout io.Writer) (operation, error) {
	if len(args) < 3 {
		return nil, errors.New("search requires a collection, k, and a vector. Run tinyvec --help")
	}
	k, err := strconv.Atoi(args[1])
	if err != nil || k <= 0 {
		return nil, errors.New("k must be a positive integer")
	}
	var vector tinyvec.Vector
	if err := json.Unmarshal([]byte(args[2]), &vector); err != nil {
		return nil, fmt.Errorf("invalid vector JSON: %w", err)
	}
	var options tinyvec.SearchOptions
	for flags := args[3:]; len(flags) > 0; flags = flags[2:] {
		if len(flags) < 2 {
			return nil, fmt.Errorf("missing value for %q", flags[0])
		}
		switch flags[0] {
		case "--where":
			if options.Where != nil {
				return nil, errors.New("--where can only be specified once")
			}
			if err := json.Unmarshal([]byte(flags[1]), &options.Where); err != nil {
				return nil, fmt.Errorf("invalid --where JSON: %w", err)
			}
			if options.Where == nil {
				return nil, errors.New("--where must be a JSON object")
			}
		case "--filter":
			if options.Filter != nil {
				return nil, errors.New("--filter can only be specified once")
			}
			options.Filter = json.RawMessage(flags[1])
			if !json.Valid(options.Filter) {
				return nil, errors.New("invalid --filter JSON")
			}
		default:
			return nil, fmt.Errorf("unknown search option %q", flags[0])
		}
	}
	return func(ctx context.Context, db *tinyvec.DB) error {
		matches, err := db.SearchWithOptions(ctx, args[0], vector, k, options)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(matches)
	}, nil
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
