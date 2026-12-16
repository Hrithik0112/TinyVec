package tinyvec_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Hrithik0112/TinyVec"
)

func TestSearchMetadataFilters(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "vectors.db"))
	if err := db.CreateCollection(ctx, "docs", 2); err != nil {
		t.Fatal(err)
	}
	input := `{"id":"best","vector":[1,0],"metadata":{"tag":"other","active":true}}
{"id":"b","vector":[1,1],"metadata":{"tag":"engineering","active":true,"version":9.007199254740993e15,"x.y":null}}
{"id":"a","vector":[1,1],"metadata":{"tag":"engineering","active":true,"version":9007199254740993,"x.y":null}}
{"id":"wrong-version","vector":[1,0],"metadata":{"tag":"engineering","active":true,"version":9007199254740992,"x.y":null}}
{"id":"missing-key","vector":[1,0],"metadata":{"tag":"engineering","active":true,"version":9007199254740993}}
{"id":"wrong-type","vector":[1,0],"metadata":{"tag":"engineering","active":1,"version":9007199254740993,"x.y":null}}
{"id":"no-object","vector":[1,0],"metadata":["engineering"]}
{"id":"no-metadata","vector":[1,0]}`
	if _, err := db.ImportJSONL(ctx, "docs", strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	query := tinyvec.Vector{1, 0}
	options := tinyvec.SearchOptions{Where: map[string]json.RawMessage{
		"tag": json.RawMessage(`"engineering"`), "active": json.RawMessage(`true`),
		"version": json.RawMessage(`9007199254740993.0`), "x.y": json.RawMessage(`null`),
	}}
	matches, err := db.SearchWithOptions(ctx, "docs", query, 2, options)
	if err != nil || len(matches) != 2 || matches[0].ID != "a" || matches[1].ID != "b" {
		t.Fatalf("filtered search returned %+v, %v", matches, err)
	}
	options.Where["tag"] = json.RawMessage(`"unknown"`)
	matches, err = db.SearchWithOptions(ctx, "docs", query, 2, options)
	if err != nil || matches == nil || len(matches) != 0 {
		t.Fatalf("search with no matches returned %+v, %v", matches, err)
	}
	for _, invalid := range []json.RawMessage{nil, json.RawMessage(`true false`), json.RawMessage(`[]`), json.RawMessage(`{}`)} {
		options.Where["tag"] = invalid
		if _, err := db.SearchWithOptions(ctx, "docs", query, 2, options); err == nil {
			t.Errorf("accepted invalid filter value %q", invalid)
		}
	}
}

func TestCollectionInspectionAndExportRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "source.db"))
	if infos, err := db.ListCollections(ctx); err != nil || infos == nil || len(infos) != 0 {
		t.Fatalf("empty database returned %+v, %v", infos, err)
	}
	for _, name := range []string{"empty", "docs"} {
		if err := db.CreateCollection(ctx, name, 2); err != nil {
			t.Fatal(err)
		}
	}
	input := `{"id":"z","vector":[-1,0],"metadata":null}
{"id":"b","vector":[1,1],"metadata":[1,"two"]}
{"id":"a","vector":[0,1]}`
	if _, err := db.ImportJSONL(ctx, "docs", strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	want := []tinyvec.CollectionInfo{{Name: "docs", Metric: tinyvec.MetricCosine, Dimension: 2, RecordCount: 3}, {Name: "empty", Metric: tinyvec.MetricCosine, Dimension: 2}}
	if infos, err := db.ListCollections(ctx); err != nil || !reflect.DeepEqual(infos, want) {
		t.Fatalf("list returned %+v, %v", infos, err)
	}
	if info, err := db.CollectionInfo(ctx, "docs"); err != nil || info != want[0] {
		t.Fatalf("info returned %+v, %v", info, err)
	}
	if _, err := db.CollectionInfo(ctx, "missing"); !errors.Is(err, tinyvec.ErrCollectionNotFound) {
		t.Fatalf("info for missing collection: %v", err)
	}
	if count, err := db.ExportJSONL(ctx, "empty", io.Discard); err != nil || count != 0 {
		t.Fatalf("empty export returned %d, %v", count, err)
	}
	if _, err := db.ExportJSONL(ctx, "missing", io.Discard); !errors.Is(err, tinyvec.ErrCollectionNotFound) {
		t.Fatalf("export for missing collection: %v", err)
	}
	var exported bytes.Buffer
	if count, err := db.ExportJSONL(ctx, "docs", &exported); err != nil || count != 3 {
		t.Fatalf("export returned %d, %v", count, err)
	}
	const wantJSONL = `{"id":"a","vector":[0,1]}
{"id":"b","vector":[1,1],"metadata":[1,"two"]}
{"id":"z","vector":[-1,0],"metadata":null}
`
	if exported.String() != wantJSONL {
		t.Fatalf("exported %s", exported.String())
	}
	destination := openDB(t, filepath.Join(t.TempDir(), "destination.db"))
	if err := destination.CreateCollection(ctx, "copy", 2); err != nil {
		t.Fatal(err)
	}
	if count, err := destination.ImportJSONL(ctx, "copy", &exported); err != nil || count != 3 {
		t.Fatalf("round-trip import returned %d, %v", count, err)
	}
	var copied bytes.Buffer
	if count, err := destination.ExportJSONL(ctx, "copy", &copied); err != nil || count != 3 || copied.String() != wantJSONL {
		t.Fatalf("round-trip export returned %d, %v, %s", count, err, copied.String())
	}
}

func TestListRecordsPagination(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "pages.db"))
	for _, name := range []string{"docs", "empty"} {
		if err := db.CreateCollection(ctx, name, 2); err != nil {
			t.Fatal(err)
		}
	}
	input := `{"id":"c","vector":[1,0]}
{"id":"b","vector":[0,1],"metadata":null}
{"id":"a","vector":[1,1],"metadata":{"label":"first"}}`
	if _, err := db.ImportJSONL(ctx, "docs", strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	first, err := db.ListRecords(ctx, "docs", "", 2)
	want := tinyvec.RecordPage{Records: []tinyvec.RecordSummary{
		{ID: "a", Metadata: json.RawMessage(`{"label":"first"}`)},
		{ID: "b", Metadata: json.RawMessage(`null`)},
	}, NextAfter: "b"}
	if err != nil || !reflect.DeepEqual(first, want) {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	if err := db.Delete(ctx, "docs", first.NextAfter); err != nil {
		t.Fatal(err)
	}
	last, err := db.ListRecords(ctx, "docs", first.NextAfter, 1)
	if err != nil || len(last.Records) != 1 || last.Records[0].ID != "c" || last.NextAfter != "" {
		t.Fatalf("last page = %+v, %v", last, err)
	}
	if page, err := db.ListRecords(ctx, "docs", "c", 1); err != nil || page.Records == nil || len(page.Records) != 0 {
		t.Fatalf("page beyond the last ID = %+v, %v", page, err)
	}
	if page, err := db.ListRecords(ctx, "empty", "", 1); err != nil || page.Records == nil || len(page.Records) != 0 {
		t.Fatalf("empty collection page = %+v, %v", page, err)
	}
	if _, err := db.ListRecords(ctx, "missing", "", 1); !errors.Is(err, tinyvec.ErrCollectionNotFound) {
		t.Fatalf("missing collection = %v", err)
	}
	if _, err := db.ListRecords(ctx, "docs", "", 0); err == nil {
		t.Fatal("accepted zero limit")
	}
}

func TestApproxIndexSnapshot(t *testing.T) {
	ctx := context.Background()
	db := openDB(t, filepath.Join(t.TempDir(), "approx.db"))
	if _, err := db.BuildApproxIndex(ctx, "missing"); !errors.Is(err, tinyvec.ErrCollectionNotFound) {
		t.Fatalf("missing collection = %v", err)
	}
	if err := db.CreateCollection(ctx, "docs", 2); err != nil {
		t.Fatal(err)
	}
	input := `{"id":"b","vector":[1,0]}
{"id":"a","vector":[1,0],"metadata":{"label":"original"}}
{"id":"opposite","vector":[-1,0]}`
	if _, err := db.ImportJSONL(ctx, "docs", strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	index, err := db.BuildApproxIndex(ctx, "docs")
	if err != nil {
		t.Fatal(err)
	}
	query := tinyvec.Vector{1, 0}
	want, err := db.Search(ctx, "docs", query, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(ctx, "docs", "a"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		actual, err := index.Search(ctx, query, 2)
		if err != nil || !reflect.DeepEqual(actual, want) {
			t.Fatalf("approximate search = %+v, %v, want %+v", actual, err, want)
		}
		actual[0].Metadata[0] = '!'
	}
	if _, err := index.Search(ctx, tinyvec.Vector{0, 0}, 2); err == nil {
		t.Fatal("accepted zero vector")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := index.Search(canceled, query, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search = %v", err)
	}
}
