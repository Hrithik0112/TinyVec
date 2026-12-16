package tinyvec

import "math"

// Metric identifies the ranking function for a collection.
type Metric string

const (
	MetricCosine    Metric = "cosine"
	MetricDot       Metric = "dot"
	MetricEuclidean Metric = "euclidean"
)

func (metric Metric) score(query []float32, queryNorm float64, blob []byte, storedNorm float64) float64 {
	if metric == MetricEuclidean {
		var squares float64
		for i, component := range query {
			delta := float64(component) - float64(decodeComponent(blob[i*4:]))
			squares += delta * delta
		}
		return -math.Sqrt(squares)
	}
	var dot float64
	for i, component := range query {
		dot += float64(component) * float64(decodeComponent(blob[i*4:]))
	}
	if metric == MetricDot {
		return dot
	}
	return max(-1, min(1, dot/(queryNorm*storedNorm)))
}
