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
  list <collection> [--limit <n>] [--after <id>]   List record IDs and metadata
  upsert <collection> <record-json>             Insert or replace a record
  get <collection> <id>                         Read a record
  delete <collection> <id>                      Delete a record
  import <collection> <file|->                   Import JSONL (use - for stdin)
  export <collection>                           Export JSONL to stdout
  search <collection> <k> <vector-json> [--where <object-json>]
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
	case "collections":
		argCount = 0
	case "info", "export":
		argCount = 1
	case "create", "upsert", "get", "delete", "import":
		argCount = 2
	case "search":
		argCount = 3
		if len(args) == 5 && args[3] == "--where" {
			argCount = 5
		}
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
	case "search":
		k, err := strconv.Atoi(args[1])
		if err != nil || k <= 0 {
			return nil, errors.New("k must be a positive integer")
		}
		var vector tinyvec.Vector
		if err := json.Unmarshal([]byte(args[2]), &vector); err != nil {
			return nil, fmt.Errorf("invalid vector JSON: %w", err)
		}
		var options tinyvec.SearchOptions
		if len(args) == 5 {
			if err := json.Unmarshal([]byte(args[4]), &options.Where); err != nil {
				return nil, fmt.Errorf("invalid --where JSON: %w", err)
			}
			if options.Where == nil {
				return nil, errors.New("--where must be a JSON object")
			}
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			matches, err := db.SearchWithOptions(ctx, collection, vector, k, options)
			if err != nil {
				return err
			}
			return encoder.Encode(matches)
		}, nil
	default:
		return nil, fmt.Errorf("unknown command %q. Run tinyvec --help", name)
	}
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
