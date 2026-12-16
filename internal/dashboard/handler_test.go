package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hrithik0112/TinyVec"
)

func TestDashboardAPI(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fieldnotes.db")
	writer, err := tinyvec.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := writer.CreateCollection(ctx, "fieldnotes", 3); err != nil {
		t.Fatal(err)
	}
	sample, err := os.Open("../../examples/fieldnotes.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer sample.Close()
	if count, err := writer.ImportJSONL(ctx, "fieldnotes", sample); err != nil || count != 8 {
		t.Fatalf("sample import: %d, %v", count, err)
	}
	if err := writer.BuildVectorIndex(ctx, "fieldnotes", 3); err != nil {
		t.Fatal(err)
	}
	pending := tinyvec.Record{
		ID: "09-pending", Vector: tinyvec.Vector{1, 0, 0},
		Text: "Pending record", Metadata: json.RawMessage(`{"value":9007199254740993}`),
	}
	if err := writer.Upsert(ctx, "fieldnotes", pending); err != nil {
		t.Fatal(err)
	}
	reader, err := tinyvec.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := reader.Upsert(ctx, "fieldnotes", tinyvec.Record{ID: "blocked", Vector: pending.Vector}); err == nil {
		t.Fatal("read-only database accepted an upsert")
	}
	if _, err := writer.Get(ctx, "fieldnotes", "blocked"); !errors.Is(err, tinyvec.ErrRecordNotFound) {
		t.Fatalf("unexpected record in writer: %v", err)
	}
	handler := NewHandler(reader, "127.0.0.1:8080")
	request := func(method, route, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:8080"+route, strings.NewReader(body))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s: status %d, want %d: %s", method, route, response.Code, status, response.Body)
		}
		return response
	}
	page := request(http.MethodGet, "/", "", http.StatusOK)
	if !strings.Contains(page.Body.String(), `id="root"`) || page.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("dashboard HTML or security policy missing")
	}
	request(http.MethodGet, "/app.js", "", http.StatusOK)
	request(http.MethodGet, "/app.css", "", http.StatusOK)
	if font := request(http.MethodGet, "/geist-latin-wght-normal.woff2", "", http.StatusOK); font.Header().Get("Content-Type") != "font/woff2" {
		t.Fatalf("unexpected font content type: %q", font.Header().Get("Content-Type"))
	}
	request(http.MethodGet, "/geist-mono-latin-wght-normal.woff2", "", http.StatusOK)
	collections := request(http.MethodGet, "/api/collections", "", http.StatusOK)
	if !strings.Contains(collections.Body.String(), `"record_count":9`) {
		t.Fatalf("collections: %s", collections.Body)
	}
	index := request(http.MethodGet, "/api/index?collection=fieldnotes", "", http.StatusOK)
	if !strings.Contains(index.Body.String(), `"indexed_records":8,"pending_records":1`) {
		t.Fatalf("index stats: %s", index.Body)
	}
	first := request(http.MethodGet, "/api/records?collection=fieldnotes&limit=5", "", http.StatusOK)
	if !strings.Contains(first.Body.String(), `"next_after":"05-ivf-clusters"`) {
		t.Fatalf("records page: %s", first.Body)
	}
	second := request(http.MethodGet, "/api/records?collection=fieldnotes&limit=5&after=05-ivf-clusters", "", http.StatusOK)
	if strings.Contains(second.Body.String(), "next_after") || !strings.Contains(second.Body.String(), "06-query-latency") || !strings.Contains(second.Body.String(), "09-pending") {
		t.Fatalf("last records page: %s", second.Body)
	}
	record := request(http.MethodGet, "/api/record?collection=fieldnotes&id=09-pending", "", http.StatusOK)
	if !strings.Contains(record.Body.String(), "9007199254740993") || !strings.Contains(record.Body.String(), `"text":"Pending record"`) {
		t.Fatalf("pending record: %s", record.Body)
	}
	for _, mode := range []string{"exact", "ivf", "keyword", "hybrid"} {
		body := `{"collection":"fieldnotes","mode":"` + mode + `","vector":[1,0,0],"text":"BM25","k":3,"probes":3,"compare":true}`
		result := request(http.MethodPost, "/api/search", body, http.StatusOK)
		var decoded searchResponse
		if err := json.Unmarshal(result.Body.Bytes(), &decoded); err != nil || len(decoded.Matches) == 0 || decoded.ElapsedMS < 0 {
			t.Fatalf("%s search: %s, %v", mode, result.Body, err)
		}
		if mode == "ivf" && (decoded.Exact == nil || decoded.Overlap == nil || *decoded.Overlap != 3) {
			t.Fatalf("IVF comparison: %s", result.Body)
		}
	}
	filtered := request(http.MethodPost, "/api/search", `{"collection":"fieldnotes","mode":"exact","vector":[1,0,0],"k":5,"where":{"value":9007199254740993}}`, http.StatusOK)
	var result searchResponse
	if err := json.Unmarshal(filtered.Body.Bytes(), &result); err != nil || len(result.Matches) != 1 || result.Matches[0].ID != pending.ID {
		t.Fatalf("exact metadata filter: %s, %v", filtered.Body, err)
	}
	request(http.MethodPost, "/api/search", `{"collection":"fieldnotes","k":1,"mode":"exact","vector":[1,0]}`, http.StatusBadRequest)
	request(http.MethodPost, "/api/search", `{} {}`, http.StatusBadRequest)
	request(http.MethodPost, "/api/collections", "{}", http.StatusMethodNotAllowed)
	request(http.MethodGet, "/api/record?collection=fieldnotes&id=missing", "", http.StatusNotFound)
	for _, origin := range []string{"http://example.invalid", "http://127.0.0.1:8081"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/collections", nil)
		req.Header.Set("Origin", origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusForbidden {
			t.Fatalf("accepted cross-origin request from %s", origin)
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://example.invalid/api/collections", nil))
	if response.Code != http.StatusForbidden {
		t.Fatal("accepted a non-local Host")
	}
}

func TestReadOnlyOpenDoesNotCreateDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	if db, err := tinyvec.OpenReadOnly(context.Background(), path); err == nil {
		db.Close()
		t.Fatal("opened a nonexistent database")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only open created a database: %v", err)
	}
}
