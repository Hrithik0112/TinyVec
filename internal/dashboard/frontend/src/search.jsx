import {useEffect, useRef, useState} from "react";
import {formatCount, request} from "./api.js";
import {RecordTable} from "./records.jsx";

const modes = {exact: "Exact", ivf: "IVF", keyword: "Keyword", hybrid: "Hybrid"};

function milliseconds(value) {
  return value < 0.01 ? "<0.01 ms" : `${value.toFixed(2)} ms`;
}

function QueryPreview({mode, probes, k, metric}) {
  const ranking = {
    exact: `${metric === "euclidean" ? "Euclidean" : metric === "dot" ? "Dot product" : "Cosine"} scoring`,
    ivf: `${probes || 1} ${Number(probes) === 1 ? "probe" : "probes"} + pending`,
    keyword: "BM25 ranking",
    hybrid: "Rank fusion",
  }[mode];
  const input = {exact: "Vector", ivf: "Vector", keyword: "Keywords", hybrid: "Vector + keywords"}[mode];
  return (
    <div className="query-preview">
      <div className="query-flow" aria-label="Query stages">
        <span>{input}</span><b aria-hidden="true">→</b><span>{ranking}</span><b aria-hidden="true">→</b><span>Top {k || "K"}</span>
      </div>
      <p>Run a search to see matching records.</p>
    </div>
  );
}

function Comparison({result, selected, setSelected}) {
  const maximum = Math.max(result.elapsed_ms, result.exact.elapsed_ms, 0.01);
  const exactCount = result.exact.matches.length;
  return (
    <div className="comparison">
      <div className="comparison-times">
        {[{name: "IVF", run: result}, {name: "Exact", run: result.exact}].map(({name, run}) => (
          <div className="timing" key={name}>
            <span>{name}</span>
            <meter min="0" max={maximum} value={run.elapsed_ms} aria-label={`${name} query time in milliseconds`}/>
            <strong className="mono">{milliseconds(run.elapsed_ms)}</strong>
          </div>
        ))}
      </div>
      <p className="overlap"><strong className="mono">{result.overlap}/{exactCount}</strong> exact matches also returned by IVF</p>
      <fieldset className="result-choice">
        <legend className="sr-only">Results to display</legend>
        <div className="segments">
          <label><input type="radio" name="result-view" checked={selected === "ivf"} onChange={() => setSelected("ivf")}/><span>IVF matches</span></label>
          <label><input type="radio" name="result-view" checked={selected === "exact"} onChange={() => setSelected("exact")}/><span>Exact matches</span></label>
        </div>
      </fieldset>
    </div>
  );
}

function Results({result, mode, probes, k, metric, busy, reference, onReference, onInspect}) {
  const run = result?.exact && reference === "exact" ? result.exact : result;
  const count = run?.matches.length;
  return (
    <section className="panel results" aria-labelledby="results-title" aria-live="polite" aria-busy={busy}>
      <div className="panel-heading">
        <h2 id="results-title">Results</h2>
        {result && <span className="run-mode">{modes[result.mode]}</span>}
      </div>
      {busy ? <div className="query-preview"><p>Searching…</p></div> : !result ? (
        <QueryPreview mode={mode} probes={probes} k={k} metric={metric}/>
      ) : <>
        {result.exact && <Comparison result={result} selected={reference} setSelected={onReference}/>}
        <div className="results-summary">
          <span>{formatCount(count)} {count === 1 ? "match" : "matches"}</span>
          {!result.exact && <strong className="mono accent">{milliseconds(run.elapsed_ms)}</strong>}
        </div>
        {count ? <RecordTable records={run.matches} scored onInspect={onInspect}/> : <p className="empty-table">No matches for this query.</p>}
      </>}
    </section>
  );
}

export function Search({collection, index, onInspect}) {
  const [mode, setMode] = useState("exact");
  const [vector, setVector] = useState(() => collection.dimension <= 32
    ? JSON.stringify(Array.from({length: collection.dimension}, (_, i) => i === 0 ? 1 : 0)) : "");
  const [keywords, setKeywords] = useState("");
  const [k, setK] = useState("5");
  const [probes, setProbes] = useState("1");
  const [compare, setCompare] = useState(true);
  const [filter, setFilter] = useState("");
  const [filterType, setFilterType] = useState("where");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState(null);
  const [reference, setReference] = useState("ivf");
  const pending = useRef(null);
  const indexed = mode === "ivf";
  const usesKeywords = mode === "keyword" || mode === "hybrid";

  useEffect(() => () => pending.current?.abort(), []);

  async function runSearch(event) {
    event.preventDefault();
    setError("");
    const payload = {collection: collection.name, mode, k: Number(k)};
    if (mode !== "keyword") {
      try {
        payload.vector = JSON.parse(vector);
      } catch {
        setError("Enter a JSON array for the query vector.");
        return;
      }
      if (!Array.isArray(payload.vector) || !payload.vector.every(Number.isFinite)) {
        setError("Enter a JSON array of finite numbers for the query vector.");
        return;
      }
    }
    if (usesKeywords) payload.text = keywords;
    if (indexed) {
      payload.probes = Number(probes);
      payload.compare = compare;
    }
    let body = JSON.stringify(payload);
    const rawFilter = filter.trim();
    if (rawFilter) {
      try {
        const parsed = JSON.parse(rawFilter);
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) throw new Error();
      } catch {
        setError("Enter a JSON object for the metadata filter.");
        return;
      }
      // Keep the filter's original number spellings so the browser never rounds them.
      body = `${body.slice(0, -1)},"${filterType}":${rawFilter}}`;
    }

    pending.current?.abort();
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    setResult(null);
    try {
      const response = await request("/api/search", controller.signal, {method: "POST", headers: {"Content-Type": "application/json"}, body});
      if (!controller.signal.aborted) {
        setReference("ivf");
        setResult({...response, mode});
      }
    } catch (err) {
      if (!controller.signal.aborted) setError(err.message);
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  return (
    <div className="search-workspace">
      <section className="panel query-panel" aria-labelledby="query-title">
        <div className="panel-heading"><h2 id="query-title">Search playground</h2></div>
        <form className="query-form" onSubmit={runSearch}>
          <fieldset className="mode-group">
            <legend>Search mode</legend>
            <div className="segments">
              {Object.entries(modes).map(([value, label]) => (
                <label key={value}><input type="radio" name="mode" checked={mode === value} onChange={() => setMode(value)}/><span>{label}</span></label>
              ))}
            </div>
          </fieldset>
          {mode !== "keyword" && <label className="field">
            <span>Query vector</span>
            <textarea spellCheck="false" rows="3" value={vector} required onChange={(event) => setVector(event.target.value)} aria-describedby="vector-size"/>
            <small id="vector-size">{formatCount(collection.dimension)} components</small>
          </label>}
          {usesKeywords && <label className="field">Keyword query
            <input type="text" value={keywords} required onChange={(event) => setKeywords(event.target.value)} placeholder="FTS5 query" spellCheck="false"/>
          </label>}
          <div className="form-row">
            <label className="field">Top K<input type="number" min="1" max="100" value={k} step="1" required onChange={(event) => setK(event.target.value)}/></label>
            {indexed && <label className="field">Probes<input type="number" min="1" max="256" value={probes} step="1" required onChange={(event) => setProbes(event.target.value)}/></label>}
          </div>
          {indexed && <label className="check"><input type="checkbox" checked={compare} onChange={(event) => setCompare(event.target.checked)}/> Compare with exact search</label>}
          {indexed && index.data === null && <p className="notice">Build an index with <code>tinyvec vector-index-build</code> to use IVF.</p>}
          <details className="filters">
            <summary>Metadata filter</summary>
            <label className="field">Filter type
              <select value={filterType} onChange={(event) => setFilterType(event.target.value)}><option value="where">Equality fields</option><option value="filter">Filter expression</option></select>
            </label>
            <label className="field">Filter JSON
              <textarea rows="3" spellCheck="false" value={filter} onChange={(event) => setFilter(event.target.value)}
                placeholder={filterType === "where" ? '{"category":"guide"}' : '{"field":"year","gte":2024}'}/>
            </label>
          </details>
          <p className="sr-only" role="status">{busy ? "Searching…" : result ? `${result.matches.length} matches returned.` : ""}</p>
          {error && <p className="notice error" role="alert">{error}</p>}
          <button type="submit" className="primary" disabled={busy || (indexed && !index.data)}>
            {busy ? "Searching…" : "Run search"}
          </button>
        </form>
      </section>
      <Results {...{result, mode, probes, k, metric: collection.metric, busy, reference, onReference: setReference, onInspect}}/>
    </div>
  );
}
