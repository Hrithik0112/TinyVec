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
  upsert <collection> <record-json>             Insert or replace a record
  get <collection> <id>                         Read a record
  delete <collection> <id>                      Delete a record
  import <collection> <file|->                   Import JSONL (use - for stdin)
  search <collection> <k> <vector-json>          Find the top k matches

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
	argCount := 2
	if name == "search" {
		argCount = 3
	}
	if len(args) != argCount {
		return nil, fmt.Errorf("invalid arguments for %q. Run tinyvec --help", name)
	}
	collection, argument := args[0], args[1]
	encoder := json.NewEncoder(stdout)
	switch name {
	case "create":
		dimension, err := strconv.Atoi(argument)
		if err != nil || dimension <= 0 {
			return nil, errors.New("dimension must be a positive integer")
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.CreateCollection(ctx, collection, dimension)
		}, nil
	case "upsert":
		var record tinyvec.Record
		if err := json.Unmarshal([]byte(argument), &record); err != nil {
			return nil, fmt.Errorf("invalid record JSON: %w", err)
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.Upsert(ctx, collection, record)
		}, nil
	case "get":
		return func(ctx context.Context, db *tinyvec.DB) error {
			record, err := db.Get(ctx, collection, argument)
			if err != nil {
				return err
			}
			return encoder.Encode(record)
		}, nil
	case "delete":
		return func(ctx context.Context, db *tinyvec.DB) error {
			return db.Delete(ctx, collection, argument)
		}, nil
	case "import":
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
	case "search":
		k, err := strconv.Atoi(argument)
		if err != nil || k <= 0 {
			return nil, errors.New("k must be a positive integer")
		}
		var vector tinyvec.Vector
		if err := json.Unmarshal([]byte(args[2]), &vector); err != nil {
			return nil, fmt.Errorf("invalid vector JSON: %w", err)
		}
		return func(ctx context.Context, db *tinyvec.DB) error {
			matches, err := db.Search(ctx, collection, vector, k)
			if err != nil {
				return err
			}
			return encoder.Encode(matches)
		}, nil
	default:
		return nil, fmt.Errorf("unknown command %q. Run tinyvec --help", name)
	}
}
