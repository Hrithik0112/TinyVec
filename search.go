package tinyvec

import (
	"bytes"
	"container/heap"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
)

// Vector is an embedding with numeric components.
type Vector []float32

// UnmarshalJSON decodes a vector without treating null components as zeros.
func (v *Vector) UnmarshalJSON(data []byte) error {
	var components []*float32
	if err := json.Unmarshal(data, &components); err != nil {
		return err
	}
	if components == nil {
		return errors.New("vector must be a JSON array")
	}
	vector := make(Vector, len(components))
	for i, component := range components {
		if component == nil {
			return fmt.Errorf("vector component %d must be a number", i)
		}
		vector[i] = *component
	}
	*v = vector
	return nil
}

// Match is a record's ID, search score, and optional metadata. Higher scores rank first.
type Match struct {
	ID       string          `json:"id"`
	Score    float64         `json:"score"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// Search scores every record in the collection and returns up to k matches,
// ordered by decreasing score and then by ascending ID.
func (db *DB) Search(ctx context.Context, collection string, vector []float32, k int) ([]Match, error) {
	return db.SearchWithOptions(ctx, collection, vector, k, SearchOptions{})
}

// SearchOptions controls which records are eligible for ranking.
type SearchOptions struct {
	// Where matches top-level metadata fields against JSON scalar values.
	// All fields must match. A missing field differs from an explicit null.
	Where map[string]json.RawMessage
	// Filter is a JSON predicate or logical expression. When Where is also
	// specified, a record must satisfy both.
	Filter json.RawMessage
}

// SearchWithOptions ranks eligible records by the same order as Search.
func (db *DB) SearchWithOptions(ctx context.Context, collection string, vector []float32, k int, options SearchOptions) ([]Match, error) {
	if k <= 0 {
		return nil, errors.New("k must be positive")
	}
	tx, err := db.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	config, err := getCollectionConfig(ctx, tx, collection)
	if err != nil {
		return nil, err
	}
	return searchExact(ctx, tx, collection, config, vector, k, options)
}

func searchExact(ctx context.Context, tx *sql.Tx, collection string, config collectionConfig, vector []float32, k int, options SearchOptions) ([]Match, error) {
	query, args, err := exactSearchQuery(collection, options)
	if err != nil {
		return nil, err
	}
	return searchVectors(ctx, tx, config, vector, k, query, args)
}

func exactSearchQuery(collection string, options SearchOptions) (string, []any, error) {
	condition, args, err := compileSearchFilter(options)
	if err != nil {
		return "", nil, err
	}
	return `SELECT id, vector, norm, metadata FROM records WHERE collection = ?` + condition, append([]any{collection}, args...), nil
}

func searchVectors(ctx context.Context, tx *sql.Tx, config collectionConfig, vector []float32, k int, query string, args []any) ([]Match, error) {
	if k <= 0 {
		return nil, errors.New("k must be positive")
	}
	norm, err := config.norm(vector)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	matches := make(matchHeap, 0)
	var id string
	var blob, metadata sql.RawBytes
	var storedNorm float64
	for rows.Next() {
		if err := rows.Scan(&id, &blob, &storedNorm, &metadata); err != nil {
			return nil, err
		}
		if len(blob)%4 != 0 || len(blob)/4 != config.dimension {
			return nil, fmt.Errorf("record %q has an invalid stored vector", id)
		}
		score := config.metric.score(vector, norm, blob, storedNorm)
		if len(matches) == k && !scoreRanksBefore(score, id, matches[0]) {
			continue
		}
		// RawBytes may be reused by the next call to Next or Scan.
		candidate := Match{ID: id, Score: score, Metadata: bytes.Clone(metadata)}
		if len(matches) < k {
			heap.Push(&matches, candidate)
		} else {
			matches[0] = candidate
			heap.Fix(&matches, 0)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(matches, func(i, j int) bool { return ranksBefore(matches[i], matches[j]) })
	return matches, nil
}

func vectorNorm(vector []float32, dimension int) (float64, error) {
	return (collectionConfig{dimension: dimension, metric: MetricCosine}).norm(vector)
}

func (config collectionConfig) norm(vector []float32) (float64, error) {
	if len(vector) != config.dimension {
		return 0, fmt.Errorf("expected %d vector components, got %d", config.dimension, len(vector))
	}
	var squares float64
	for i, component := range vector {
		value := float64(component)
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return 0, fmt.Errorf("vector component %d must be finite", i)
		}
		squares += value * value
	}
	if squares == 0 && config.metric == MetricCosine {
		return 0, errors.New("cosine similarity requires a nonzero vector")
	}
	return math.Sqrt(squares), nil
}

func ranksBefore(a, b Match) bool {
	return scoreRanksBefore(a.Score, a.ID, b)
}

func scoreRanksBefore(score float64, id string, b Match) bool {
	if score == b.Score {
		return id < b.ID
	}
	return score > b.Score
}

// The lowest-ranked match stays at the root so it can be replaced in O(log k).
type matchHeap []Match

func (h matchHeap) Len() int           { return len(h) }
func (h matchHeap) Less(i, j int) bool { return ranksBefore(h[j], h[i]) }
func (h matchHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *matchHeap) Push(value any)    { *h = append(*h, value.(Match)) }
func (h *matchHeap) Pop() any {
	last := len(*h) - 1
	value := (*h)[last]
	(*h)[last] = Match{}
	*h = (*h)[:last]
	return value
}
