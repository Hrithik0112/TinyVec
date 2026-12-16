package tinyvec

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
)

const annSchema = `
	CREATE TABLE ann_indexes (
		collection TEXT PRIMARY KEY REFERENCES collections(name) ON DELETE CASCADE ON UPDATE CASCADE
	) WITHOUT ROWID;
	CREATE TABLE ann_centroids (
		collection TEXT NOT NULL REFERENCES ann_indexes(collection) ON DELETE CASCADE ON UPDATE CASCADE,
		bucket INTEGER NOT NULL, vector BLOB NOT NULL, norm REAL NOT NULL,
		PRIMARY KEY (collection, bucket)
	) WITHOUT ROWID;
	CREATE TABLE ann_members (
		collection TEXT NOT NULL, id TEXT NOT NULL, bucket INTEGER NOT NULL,
		PRIMARY KEY (collection, id),
		FOREIGN KEY (collection, bucket) REFERENCES ann_centroids(collection, bucket) ON DELETE CASCADE ON UPDATE CASCADE,
		FOREIGN KEY (collection, id) REFERENCES records(collection, id) ON DELETE CASCADE
	) WITHOUT ROWID;
	CREATE INDEX ann_bucket_members ON ann_members(collection, bucket, id);
	CREATE TABLE ann_pending (
		collection TEXT NOT NULL REFERENCES ann_indexes(collection) ON DELETE CASCADE ON UPDATE CASCADE,
		id TEXT NOT NULL, PRIMARY KEY (collection, id),
		FOREIGN KEY (collection, id) REFERENCES records(collection, id) ON DELETE CASCADE
	) WITHOUT ROWID;
	CREATE TRIGGER ann_record_insert AFTER INSERT ON records
	WHEN EXISTS (SELECT 1 FROM ann_indexes WHERE collection = new.collection) BEGIN
		INSERT INTO ann_pending VALUES (new.collection, new.id) ON CONFLICT DO NOTHING;
	END;
	CREATE TRIGGER ann_record_update AFTER UPDATE OF vector ON records
	WHEN old.vector <> new.vector AND EXISTS (SELECT 1 FROM ann_indexes WHERE collection = new.collection) BEGIN
		DELETE FROM ann_members WHERE collection = new.collection AND id = new.id;
		INSERT INTO ann_pending VALUES (new.collection, new.id) ON CONFLICT DO NOTHING;
	END;
	PRAGMA user_version = 3;
`

// ErrVectorIndexNotFound indicates that a collection has no persistent index.
var ErrVectorIndexNotFound = errors.New("vector index not found")

// VectorIndexInfo describes the active IVF index and its unclustered writes.
type VectorIndexInfo struct {
	Clusters       int   `json:"clusters"`
	IndexedRecords int64 `json:"indexed_records"`
	PendingRecords int64 `json:"pending_records"`
}

// VectorIndexInfo reports actual clusters, assigned records, and pending writes.
func (db *DB) VectorIndexInfo(ctx context.Context, collection string) (VectorIndexInfo, error) {
	var info VectorIndexInfo
	err := db.read.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM ann_centroids WHERE collection = i.collection),
		(SELECT COUNT(*) FROM ann_members WHERE collection = i.collection),
		(SELECT COUNT(*) FROM ann_pending WHERE collection = i.collection)
		FROM ann_indexes AS i WHERE collection = ?`, collection).Scan(&info.Clusters, &info.IndexedRecords, &info.PendingRecords)
	if errors.Is(err, sql.ErrNoRows) {
		return VectorIndexInfo{}, fmt.Errorf("%w: %q", ErrVectorIndexNotFound, collection)
	}
	return info, err
}

const maxClusters = 256

type centroid struct {
	bucket int
	blob   []byte
	norm   float64
}

func routingMetric(metric Metric) Metric {
	if metric == MetricDot {
		// Euclidean clustering still places zero vectors in a defined bucket.
		return MetricEuclidean
	}
	return metric
}

// BuildVectorIndex creates or replaces a persistent IVF index in one transaction.
// Subsequent inserts and changed vectors are searched in a pending set until rebuild.
// A small collection can produce fewer clusters than requested.
func (db *DB) BuildVectorIndex(ctx context.Context, collection string, clusters int) error {
	if clusters < 1 || clusters > maxClusters {
		return fmt.Errorf("clusters must be between 1 and %d", maxClusters)
	}
	tx, err := db.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	config, err := getCollectionConfig(ctx, tx, collection)
	if err != nil {
		return err
	}
	config.metric = routingMetric(config.metric)
	sample, err := sampleVectors(ctx, tx, collection, max(512, 16*clusters))
	if err != nil {
		return err
	}
	if len(sample) == 0 {
		return errors.New("cannot build a vector index for an empty collection")
	}
	centroids, err := trainCentroids(ctx, config, sample, min(clusters, len(sample)))
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ann_indexes WHERE collection = ?`, collection); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ann_indexes VALUES (?)`, collection); err != nil {
		return err
	}
	for _, center := range centroids {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ann_centroids VALUES (?, ?, ?, ?)`, collection, center.bucket, center.blob, center.norm); err != nil {
			return err
		}
	}
	if err := assignMembers(ctx, tx, collection, config, centroids); err != nil {
		return err
	}
	return tx.Commit()
}

func sampleVectors(ctx context.Context, tx *sql.Tx, collection string, capacity int) ([][]byte, error) {
	rows, err := tx.QueryContext(ctx, `SELECT vector FROM records WHERE collection = ? ORDER BY id`, collection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rng := rand.New(rand.NewPCG(1, 2))
	sample := make([][]byte, 0, capacity)
	var blob sql.RawBytes
	for seen := 0; rows.Next(); seen++ {
		if err := rows.Scan(&blob); err != nil {
			return nil, err
		}
		if seen < capacity {
			sample = append(sample, bytes.Clone(blob))
		} else if i := rng.IntN(seen + 1); i < capacity {
			sample[i] = bytes.Clone(blob)
		}
	}
	return sample, rows.Err()
}

func trainCentroids(ctx context.Context, config collectionConfig, sample [][]byte, count int) ([]centroid, error) {
	centers := make([]centroid, count)
	var vector Vector
	var err error
	for i := range centers {
		blob := sample[i*len(sample)/count]
		vector, err = decodeVector("index sample", blob, config.dimension, vector)
		if err != nil {
			return nil, err
		}
		norm, err := config.norm(vector)
		if err != nil {
			return nil, err
		}
		centers[i] = centroid{bucket: i, blob: blob, norm: norm}
	}
	sums := make([][]float64, count)
	for i := range sums {
		sums[i] = make([]float64, config.dimension)
	}
	counts := make([]int, count)
	for range 4 {
		clear(counts)
		for _, sum := range sums {
			clear(sum)
		}
		for _, blob := range sample {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			vector, err = decodeVector("index sample", blob, config.dimension, vector)
			if err != nil {
				return nil, err
			}
			norm, err := config.norm(vector)
			if err != nil {
				return nil, err
			}
			bucket := closestCentroid(config.metric, vector, norm, centers)
			counts[bucket]++
			for i, component := range vector {
				value := float64(component)
				if config.metric == MetricCosine {
					value /= norm
				}
				sums[bucket][i] += value
			}
		}
		for bucket, count := range counts {
			if count == 0 {
				continue
			}
			for i, sum := range sums[bucket] {
				vector[i] = float32(sum / float64(count))
			}
			if norm, err := config.norm(vector); err == nil {
				centers[bucket] = centroid{bucket: bucket, blob: encodeVector(vector), norm: norm}
			}
		}
	}
	return centers, nil
}

func closestCentroid(metric Metric, vector []float32, norm float64, centers []centroid) int {
	best := centers[0]
	bestScore := metric.score(vector, norm, best.blob, best.norm)
	for _, center := range centers[1:] {
		if score := metric.score(vector, norm, center.blob, center.norm); score > bestScore {
			best, bestScore = center, score
		}
	}
	return best.bucket
}

func assignMembers(ctx context.Context, tx *sql.Tx, collection string, config collectionConfig, centers []centroid) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, vector FROM records WHERE collection = ?`, collection)
	if err != nil {
		return err
	}
	defer rows.Close()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO ann_members (collection, id, bucket) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	var id string
	var blob sql.RawBytes
	var vector Vector
	for rows.Next() {
		if err := rows.Scan(&id, &blob); err != nil {
			return err
		}
		vector, err = decodeVector(id, blob, config.dimension, vector)
		if err != nil {
			return err
		}
		norm, err := config.norm(vector)
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, collection, id, closestCentroid(config.metric, vector, norm, centers)); err != nil {
			return err
		}
	}
	return rows.Err()
}

// DropVectorIndex removes a collection's persistent vector index.
func (db *DB) DropVectorIndex(ctx context.Context, collection string) error {
	result, err := db.conn.ExecContext(ctx, `DELETE FROM ann_indexes WHERE collection = ?`, collection)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("%w: %q", ErrVectorIndexNotFound, collection)
	}
	return nil
}

// SearchIndexed visits the closest IVF clusters plus all pending records and
// scores those candidates using the collection's exact metric and filters.
func (db *DB) SearchIndexed(ctx context.Context, collection string, vector []float32, k, probes int, options SearchOptions) ([]Match, error) {
	if k <= 0 {
		return nil, errors.New("k must be positive")
	}
	if probes <= 0 {
		return nil, errors.New("probes must be positive")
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
	norm, err := config.norm(vector)
	if err != nil {
		return nil, err
	}
	buckets, err := rankedBuckets(ctx, tx, collection, config, vector, norm)
	if err != nil {
		return nil, err
	}
	condition, filterArgs, err := compileSearchFilter(options)
	if err != nil {
		return nil, err
	}
	limit := min(probes, len(buckets))
	args := []any{collection}
	for _, bucket := range buckets[:limit] {
		args = append(args, bucket.id)
	}
	args = append(args, collection, collection)
	args = append(args, filterArgs...)
	query := `SELECT records.id, vector, norm, metadata FROM (
		SELECT id FROM ann_members WHERE collection = ? AND bucket IN (` + strings.Repeat("?,", limit-1) + `?)
		UNION ALL SELECT id FROM ann_pending WHERE collection = ?
	) AS candidates CROSS JOIN records ON records.collection = ? AND records.id = candidates.id WHERE 1 = 1` + condition
	return searchVectors(ctx, tx, config, vector, k, query, args)
}

type bucketScore struct {
	id    int
	score float64
}

func rankedBuckets(ctx context.Context, tx *sql.Tx, collection string, config collectionConfig, vector []float32, norm float64) ([]bucketScore, error) {
	rows, err := tx.QueryContext(ctx, `SELECT bucket, vector, norm FROM ann_centroids WHERE collection = ?`, collection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var buckets []bucketScore
	for rows.Next() {
		var bucket int
		var blob sql.RawBytes
		var centerNorm float64
		if err := rows.Scan(&bucket, &blob, &centerNorm); err != nil {
			return nil, err
		}
		if len(blob)%4 != 0 || len(blob)/4 != config.dimension {
			return nil, fmt.Errorf("invalid centroid %d", bucket)
		}
		buckets = append(buckets, bucketScore{id: bucket, score: routingMetric(config.metric).score(vector, norm, blob, centerNorm)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(buckets) == 0 {
		return nil, fmt.Errorf("%w: %q", ErrVectorIndexNotFound, collection)
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].score == buckets[j].score {
			return buckets[i].id < buckets[j].id
		}
		return buckets[i].score > buckets[j].score
	})
	return buckets, nil
}
