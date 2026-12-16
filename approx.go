package tinyvec

import (
	"bytes"
	"container/heap"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
)

// ApproxIndex is an immutable in-memory snapshot for approximate cosine search.
// It stores signed 8-bit vectors and can be queried concurrently. Rebuild it to
// include changes to the source collection.
type ApproxIndex struct {
	dimension int
	vectors   []int8
	records   []approxRecord
}

type approxRecord struct {
	RecordSummary
	norm float64
}

// BuildApproxIndex creates an independent snapshot of a collection. Closing the
// database does not affect a built index.
func (db *DB) BuildApproxIndex(ctx context.Context, collection string) (*ApproxIndex, error) {
	tx, err := db.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	config, err := getCollectionConfig(ctx, tx, collection)
	if err != nil {
		return nil, err
	}
	if config.metric != MetricCosine {
		return nil, errors.New("8-bit approximate snapshots require a cosine collection")
	}
	dimension := config.dimension
	rows, err := tx.QueryContext(ctx, `SELECT id, vector, metadata FROM records WHERE collection = ?`, collection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	index := &ApproxIndex{dimension: dimension}
	var id string
	var blob, metadata sql.RawBytes
	var vector Vector
	var quantized []int8
	for rows.Next() {
		if err := rows.Scan(&id, &blob, &metadata); err != nil {
			return nil, err
		}
		vector, err = decodeVector(id, blob, dimension, vector)
		if err != nil {
			return nil, err
		}
		if quantized == nil {
			quantized = make([]int8, dimension)
		}
		norm := quantize(quantized, vector)
		if norm == 0 {
			return nil, fmt.Errorf("record %q has an invalid stored vector", id)
		}
		index.vectors = append(index.vectors, quantized...)
		index.records = append(index.records, approxRecord{
			RecordSummary: RecordSummary{ID: id, Metadata: bytes.Clone(metadata)},
			norm:          norm,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return index, nil
}

// PayloadBytes reports the bytes used by quantized vectors, norms, IDs, and
// metadata, excluding Go container overhead and spare capacity.
func (index *ApproxIndex) PayloadBytes() int64 {
	size := int64(len(index.vectors))
	for _, record := range index.records {
		size += 8 + int64(len(record.ID)) + int64(len(record.Metadata))
	}
	return size
}

// Search returns up to k matches by approximate cosine score, ties by ID.
func (index *ApproxIndex) Search(ctx context.Context, vector []float32, k int) ([]Match, error) {
	if k <= 0 {
		return nil, errors.New("k must be positive")
	}
	if _, err := vectorNorm(vector, index.dimension); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	query := make([]int8, index.dimension)
	queryNorm := quantize(query, vector)
	matches := make(matchHeap, 0)
	for i, record := range index.records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		offset := i * index.dimension
		stored := index.vectors[offset : offset+len(query)]
		var dot int64
		for j, component := range query {
			dot += int64(component) * int64(stored[j])
		}
		score := max(-1, min(1, float64(dot)/(queryNorm*record.norm)))
		if len(matches) == k && !scoreRanksBefore(score, record.ID, matches[0]) {
			continue
		}
		candidate := Match{ID: record.ID, Score: score, Metadata: record.Metadata}
		if len(matches) < k {
			heap.Push(&matches, candidate)
		} else {
			matches[0] = candidate
			heap.Fix(&matches, 0)
		}
	}
	sort.Slice(matches, func(i, j int) bool { return ranksBefore(matches[i], matches[j]) })
	for i := range matches {
		matches[i].Metadata = bytes.Clone(matches[i].Metadata)
	}
	return matches, nil
}

func quantize(output []int8, vector []float32) float64 {
	var peak float64
	for _, value := range vector {
		peak = max(peak, math.Abs(float64(value)))
	}
	if peak == 0 || math.IsNaN(peak) || math.IsInf(peak, 0) {
		return 0
	}
	scale := 127 / peak
	var squares int64
	for i, value := range vector {
		component := int64(math.Round(float64(value) * scale))
		output[i] = int8(component)
		squares += component * component
	}
	return math.Sqrt(float64(squares))
}
