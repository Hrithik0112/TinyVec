import {useState} from "react";
import {createRoot} from "react-dom/client";
import {formatCount, urlFor, useResource} from "./api.js";
import {Search} from "./search.jsx";
import {RecordBrowser, RecordDialog} from "./records.jsx";
import "./style.css";

const metrics = {cosine: "Cosine", dot: "Dot product", euclidean: "Euclidean"};

function Sidebar({collections, active, view, onSelect, onView, onRefresh, loading}) {
  return (
    <aside className="sidebar">
      <div className="brand">
        <span className="brand-mark" aria-hidden="true"><i/><i/><i/><i/></span>
        TinyVec
      </div>
      <nav className="view-nav" aria-label="Workspace">
        <button type="button" aria-current={view === "search" ? "page" : undefined} onClick={() => onView("search")}>
          <span className="icon icon-search" aria-hidden="true"/> Search playground
        </button>
        <button type="button" aria-current={view === "records" ? "page" : undefined} onClick={() => onView("records")}>
          <span className="icon icon-records" aria-hidden="true"/> Record browser
        </button>
      </nav>
      <div className="collection-nav" role="group" aria-labelledby="collections-label">
        <div className="rail-title">
          <span id="collections-label">Collections</span>
          <button type="button" className="icon-button" aria-label="Refresh collections" title="Refresh collections" disabled={loading} onClick={onRefresh}>↻</button>
        </div>
        <div className="collection-list" aria-busy={Boolean(loading)}>
          {!collections.length && <p className="muted rail-note">{loading ? "Loading…" : "No collections"}</p>}
          {collections.map((collection) => (
            <button type="button" key={collection.name} aria-pressed={collection.name === active} onClick={() => onSelect(collection.name)}>
              <span className="collection-sign" aria-hidden="true"/>
              <span className="collection-label">{collection.name}</span>
              <span className="collection-count" aria-hidden="true">{formatCount(collection.record_count)}</span>
            </button>
          ))}
        </div>
      </div>
      <div className="connection"><span aria-hidden="true"/> Local · Read-only</div>
    </aside>
  );
}

function CollectionOverview({collection, index}) {
  const stats = index.data;
  const indexLabel = stats
    ? `${formatCount(stats.clusters)} ${stats.clusters === 1 ? "cluster" : "clusters"}`
    : index.error ? "Unavailable" : index.loading ? "Loading…" : "Not built";
  return (
    <dl className="overview" aria-label="Collection overview">
      <div><dt>Records</dt><dd className="mono">{formatCount(collection.record_count)}</dd></div>
      <div><dt>Dimensions</dt><dd className="mono">{formatCount(collection.dimension)}</dd></div>
      <div><dt>Distance metric</dt><dd>{metrics[collection.metric] || collection.metric}</dd></div>
      <div>
        <dt>Vector index</dt>
        <dd className={stats ? "accent" : undefined}>{indexLabel}</dd>
        {stats && <dd className="index-breakdown mono">{formatCount(stats.indexed_records)} indexed · {formatCount(stats.pending_records)} pending</dd>}
      </div>
    </dl>
  );
}

function Workspace({collection, revision, view}) {
  const index = useResource(urlFor("/api/index", collection.name), revision);
  const [record, setRecord] = useState(null);
  return (
    <>
      <CollectionOverview collection={collection} index={index}/>
      {index.error && <p className="notice error" role="alert">{index.error}</p>}
      <div hidden={view !== "search"}>
        <Search collection={collection} index={index} onInspect={setRecord}/>
      </div>
      <div hidden={view !== "records"}>
        <RecordBrowser collection={collection.name} revision={revision} visible={view === "records"} onInspect={setRecord}/>
      </div>
      {record !== null && <RecordDialog key={record} collection={collection.name} id={record} onClose={() => setRecord(null)}/>}
    </>
  );
}

function App() {
  const [active, setActive] = useState(null);
  const [view, setView] = useState("search");
  const [revision, setRevision] = useState(0);
  const {loading, data = [], error} = useResource("/api/collections", revision);
  const collection = data.find(({name}) => name === active) || data[0];

  return (
    <div className="shell">
      <a className="skip-link" href="#main">Skip to content</a>
      <Sidebar collections={data} active={collection?.name} view={view} onSelect={setActive} onView={setView}
        onRefresh={() => setRevision((previous) => previous + 1)} loading={loading}/>
      <main id="main" tabIndex={-1}>
        <header className="collection-header" key={collection?.name}>
          <p>{collection ? "Collection" : "Database workspace"}</p>
          <h1>{collection?.name || "TinyVec Dashboard"}</h1>
        </header>
        {error && <p className="notice error" role="alert">{error}</p>}
        {collection ? (
          <Workspace key={collection.name} collection={collection} revision={revision} view={view}/>
        ) : !error && (
          <div className="panel empty-database" role="status">
            <h2>{loading ? "Loading collections…" : "No collections yet"}</h2>
            {!loading && <p>Create a collection with the CLI, then refresh the dashboard.</p>}
          </div>
        )}
      </main>
    </div>
  );
}

createRoot(document.getElementById("root")).render(<App/>);
