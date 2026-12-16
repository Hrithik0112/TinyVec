package dashboard

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Hrithik0112/TinyVec"
)

//go:embed assets/index.html assets/app.css assets/app.js assets/*.woff2 assets/licenses.txt assets/favicon.png
var assets embed.FS

// NewHandler serves the local dashboard and its read-only API.
func NewHandler(db *tinyvec.DB, address string) http.Handler {
	_, port, _ := net.SplitHostPort(address)
	localhost := net.JoinHostPort("localhost", port)
	mux := http.NewServeMux()
	for _, asset := range []struct{ route, file, contentType string }{
		{"/{$}", "index.html", "text/html; charset=utf-8"},
		{"/app.css", "app.css", "text/css; charset=utf-8"},
		{"/app.js", "app.js", "text/javascript; charset=utf-8"},
		{"/geist-latin-wght-normal.woff2", "geist-latin-wght-normal.woff2", "font/woff2"},
		{"/geist-mono-latin-wght-normal.woff2", "geist-mono-latin-wght-normal.woff2", "font/woff2"},
		{"/licenses.txt", "licenses.txt", "text/plain; charset=utf-8"},
		{"/favicon.png", "favicon.png", "image/png"},
	} {
		mux.HandleFunc("GET "+asset.route, func(w http.ResponseWriter, _ *http.Request) {
			content, err := assets.ReadFile("assets/" + asset.file)
			if err != nil {
				http.Error(w, "Dashboard asset unavailable", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", asset.contentType)
			w.Write(content)
		})
	}
	mux.HandleFunc("GET /api/collections", func(w http.ResponseWriter, r *http.Request) {
		collections, err := db.ListCollections(r.Context())
		writeResult(w, collections, err)
	})
	mux.HandleFunc("GET /api/index", func(w http.ResponseWriter, r *http.Request) {
		collection := r.URL.Query().Get("collection")
		if _, err := db.CollectionInfo(r.Context(), collection); err != nil {
			writeResult(w, nil, err)
			return
		}
		info, err := db.VectorIndexInfo(r.Context(), collection)
		if errors.Is(err, tinyvec.ErrVectorIndexNotFound) {
			writeJSON(w, http.StatusOK, nil)
			return
		}
		writeResult(w, info, err)
	})
	mux.HandleFunc("GET /api/records", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		limit := 20
		if raw := query.Get("limit"); raw != "" {
			var err error
			limit, err = strconv.Atoi(raw)
			if err != nil || limit < 1 || limit > 100 {
				writeError(w, http.StatusBadRequest, "Page size must be between 1 and 100.")
				return
			}
		}
		page, err := db.ListRecords(r.Context(), query.Get("collection"), query.Get("after"), limit)
		if err != nil {
			writeResult(w, nil, err)
			return
		}
		records := make([]recordData, 0, len(page.Records))
		for _, record := range page.Records {
			records = append(records, recordData{ID: record.ID, Metadata: string(record.Metadata)})
		}
		writeJSON(w, http.StatusOK, struct {
			Records   []recordData `json:"records"`
			NextAfter string       `json:"next_after,omitempty"`
		}{records, page.NextAfter})
	})
	mux.HandleFunc("GET /api/record", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		record, err := db.Get(r.Context(), query.Get("collection"), query.Get("id"))
		writeResult(w, recordData{ID: record.ID, Metadata: string(record.Metadata), Text: record.Text, Vector: record.Vector}, err)
	})
	mux.HandleFunc("POST /api/search", func(w http.ResponseWriter, r *http.Request) {
		search(w, r, db)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		if r.Host != address && r.Host != localhost {
			writeError(w, http.StatusForbidden, "Use the local dashboard address printed by TinyVec.")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			writeError(w, http.StatusForbidden, "Cross-origin requests are unavailable.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

type searchRequest struct {
	Collection string                     `json:"collection"`
	Mode       string                     `json:"mode"`
	Vector     tinyvec.Vector             `json:"vector"`
	Text       string                     `json:"text"`
	K          int                        `json:"k"`
	Probes     int                        `json:"probes"`
	Compare    bool                       `json:"compare"`
	Where      map[string]json.RawMessage `json:"where"`
	Filter     json.RawMessage            `json:"filter"`
}

type searchRun struct {
	Matches   []matchData `json:"matches"`
	ElapsedMS float64     `json:"elapsed_ms"`
}

// Keep metadata as JSON text so browsers can display integers larger than 2^53 exactly.
type recordData struct {
	ID       string         `json:"id"`
	Metadata string         `json:"metadata,omitempty"`
	Text     string         `json:"text,omitempty"`
	Vector   tinyvec.Vector `json:"vector,omitempty"`
}

type matchData struct {
	ID       string  `json:"id"`
	Score    float64 `json:"score"`
	Metadata string  `json:"metadata,omitempty"`
}

func makeSearchRun(matches []tinyvec.Match, elapsed float64) searchRun {
	results := make([]matchData, 0, len(matches))
	for _, match := range matches {
		results = append(results, matchData{ID: match.ID, Score: match.Score, Metadata: string(match.Metadata)})
	}
	return searchRun{Matches: results, ElapsedMS: elapsed}
}

type searchResponse struct {
	searchRun
	Exact   *searchRun `json:"exact,omitempty"`
	Overlap *int       `json:"overlap,omitempty"`
}

func search(w http.ResponseWriter, r *http.Request, db *tinyvec.DB) {
	var request searchRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "Send one JSON search request up to 1 MiB.")
		return
	}
	if request.Collection == "" || request.K < 1 || request.K > 100 {
		writeError(w, http.StatusBadRequest, "Choose a collection and set top K between 1 and 100.")
		return
	}
	if request.Mode != "exact" && request.Mode != "ivf" && request.Mode != "keyword" && request.Mode != "hybrid" {
		writeError(w, http.StatusBadRequest, "Select a search mode.")
		return
	}
	if request.Mode == "ivf" && (request.Probes < 1 || request.Probes > 256) {
		writeError(w, http.StatusBadRequest, "Probes must be between 1 and 256.")
		return
	}
	if (request.Mode == "keyword" || request.Mode == "hybrid") && strings.TrimSpace(request.Text) == "" {
		writeError(w, http.StatusBadRequest, "Enter a keyword query.")
		return
	}
	ctx := r.Context()
	options := tinyvec.SearchOptions{Where: request.Where, Filter: request.Filter}
	start := time.Now()
	var matches []tinyvec.Match
	var err error
	switch request.Mode {
	case "exact":
		matches, err = db.SearchWithOptions(ctx, request.Collection, request.Vector, request.K, options)
	case "ivf":
		matches, err = db.SearchIndexed(ctx, request.Collection, request.Vector, request.K, request.Probes, options)
	case "keyword":
		matches, err = db.SearchText(ctx, request.Collection, request.Text, request.K, options)
	case "hybrid":
		matches, err = db.SearchHybrid(ctx, request.Collection, request.Text, request.Vector, request.K, options)
	}
	if err != nil {
		writeError(w, errorStatus(err, http.StatusBadRequest), err.Error())
		return
	}
	response := searchResponse{searchRun: makeSearchRun(matches, elapsedMS(start))}
	if request.Mode == "ivf" && request.Compare {
		start := time.Now()
		exact, err := db.SearchWithOptions(ctx, request.Collection, request.Vector, request.K, options)
		if err != nil {
			writeError(w, errorStatus(err, http.StatusBadRequest), err.Error())
			return
		}
		reference := makeSearchRun(exact, elapsedMS(start))
		response.Exact = &reference
		ids := make(map[string]bool, len(matches))
		for _, match := range matches {
			ids[match.ID] = true
		}
		overlap := 0
		for _, match := range exact {
			if ids[match.ID] {
				overlap++
			}
		}
		response.Overlap = &overlap
	}
	writeJSON(w, http.StatusOK, response)
}

func elapsedMS(start time.Time) float64 {
	return float64(time.Since(start)) / float64(time.Millisecond)
}

func writeResult(w http.ResponseWriter, value any, err error) {
	if err != nil {
		writeError(w, errorStatus(err, http.StatusInternalServerError), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func errorStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, tinyvec.ErrCollectionNotFound), errors.Is(err, tinyvec.ErrRecordNotFound):
		return http.StatusNotFound
	case errors.Is(err, tinyvec.ErrVectorIndexNotFound):
		return http.StatusConflict
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	default:
		return fallback
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
