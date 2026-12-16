# Go API guide

Import `github.com/Hrithik0112/TinyVec` as `tinyvec`. `Open(ctx, path)` creates or upgrades a file. `OpenReadOnly(ctx, path)` requires an existing database with the current schema. Close the database after its callers finish.

```go
db, err := tinyvec.OpenReadOnly(ctx, "fieldnotes.db")
if err != nil {
    return err
}
defer db.Close()

matches, err := db.SearchWithOptions(ctx, "fieldnotes", []float32{1, 0, 0}, 3, tinyvec.SearchOptions{
    Where: map[string]json.RawMessage{"category": json.RawMessage(`"guide"`)},
})
if err != nil {
    return err
}
for _, match := range matches {
    fmt.Println(match.ID, match.Score)
}
```

The snippet uses `encoding/json` and `fmt`. Load the example database by following the [Fieldnotes tutorial](tutorial.md).

| Task | API |
| --- | --- |
| Create and inspect collections | `CreateCollection`, `CreateCollectionWithMetric`, `ListCollections`, `CollectionInfo`, `RenameCollection`, `DropCollection` |
| Browse records | `Get`, `GetBatch`, `ListRecords` |
| Change records | `Upsert`, `UpsertBatch`, `Delete`, `DeleteBatch` |
| Transfer files | `ImportJSONL`, `ExportJSONL`, `Backup`, package function `Restore` |
| Search | `Search`, `SearchWithOptions`, `SearchBatch`, `SearchText`, `SearchHybrid` |
| Manage metadata indexes | `CreateMetadataIndex`, `ListMetadataIndexes`, `DropMetadataIndex` |
| Use a persistent IVF index | `BuildVectorIndex`, `VectorIndexInfo`, `SearchIndexed`, `DropVectorIndex` |
| Build a cosine-only memory snapshot | `BuildApproxIndex`, then `ApproxIndex.Search` |

Pass JSON equality fields as `SearchOptions.Where`, or a JSON expression as `SearchOptions.Filter`. Match IDs break score ties in ascending order. Check missing resources with `errors.Is` and `ErrCollectionNotFound`, `ErrRecordNotFound`, or `ErrVectorIndexNotFound`.
