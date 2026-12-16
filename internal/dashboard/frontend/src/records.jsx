import {useEffect, useRef, useState} from "react";
import {formatScore, urlFor, useResource} from "./api.js";

export function RecordTable({records, scored = false, onInspect}) {
  const columns = scored ? ["Rank", "Record", "Score", "Metadata"] : ["Record", "Metadata"];
  return (
    <div className="table-scroll" tabIndex={0} role="region" aria-label={scored ? "Ranked matches" : "Records"}>
      <table>
        <thead><tr>{columns.map((column) => <th key={column} scope="col">{column}</th>)}</tr></thead>
        <tbody>
          {records.map((record, i) => {
            const metadata = record.metadata?.trim();
            return (
              <tr key={record.id}>
                {scored && <td className="rank mono">{i + 1}</td>}
                <td><button type="button" className="record-link" onClick={() => onInspect(record.id)}>{record.id}</button></td>
                {scored && <td className="score mono" title={String(record.score)}>{formatScore(record.score)}</td>}
                <td className="metadata mono">{metadata || "—"}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

export function RecordBrowser({collection, revision, visible, onInspect}) {
  const [size, setSize] = useState(20);
  const [cursors, setCursors] = useState([""]);
  const {data, error, loading} = useResource(
    visible ? urlFor("/api/records", collection, {after: cursors.at(-1), limit: size}) : null,
    revision,
  );
  const records = data?.records || [];

  return (
    <section className="panel browser" aria-labelledby="records-title">
      <div className="panel-heading">
        <h2 id="records-title">Record browser</h2>
        <fieldset className="page-size">
          <legend>Rows per page</legend>
          <div className="segments">
            {[5, 20, 50].map((value) => (
              <label key={value}>
                <input type="radio" name="page-size" checked={size === value} onChange={() => { setSize(value); setCursors([""]); }}/>
                <span>{value}</span>
              </label>
            ))}
          </div>
        </fieldset>
      </div>
      <div aria-live="polite" aria-busy={Boolean(loading)}>
        {error ? <p className="notice error" role="alert">{error}</p> : records.length ? <RecordTable records={records} onInspect={onInspect}/> : (
          <p className="empty-table">{loading ? "Loading records…" : "No records on this page."}</p>
        )}
      </div>
      <div className="pager">
        <span className="mono">Page {cursors.length}</span>
        <div>
          <button className="secondary" type="button" disabled={Boolean(loading) || cursors.length <= 1} onClick={() => setCursors(cursors.slice(0, -1))}>Previous</button>
          <button className="secondary" type="button" disabled={Boolean(loading) || !data?.next_after} onClick={() => setCursors([...cursors, data.next_after])}>Next</button>
        </div>
      </div>
    </section>
  );
}

export function RecordDialog({collection, id, onClose}) {
  const dialog = useRef(null);
  const {data, error, loading} = useResource(urlFor("/api/record", collection, {id}));

  useEffect(() => { dialog.current.showModal(); }, []);

  return (
    <dialog ref={dialog} onClose={onClose} aria-labelledby="record-title">
      <div className="panel-heading">
        <h2 id="record-title">{id}</h2>
        <form method="dialog"><button className="icon-button" type="submit" autoFocus aria-label="Close record">×</button></form>
      </div>
      <div className="record-detail" aria-live="polite">
        {loading && <p className="muted">Loading record…</p>}
        {error && <p className="notice error" role="alert">{error}</p>}
        {data && <>
          <div><h3>Vector</h3><pre>{JSON.stringify(data.vector)}</pre></div>
          {data.text !== undefined && <div><h3>Text</h3><pre>{data.text}</pre></div>}
          {data.metadata !== undefined && <div><h3>Metadata</h3><pre>{data.metadata}</pre></div>}
        </>}
      </div>
    </dialog>
  );
}
