import { html, useCallback, useEffect, useRef, useState } from "../ui.js";
import { formatDateTime, numberFormatter } from "../utils.js";
import { collectionLabel, CollectionSelect, RawResponseDetails } from "./common.js";

const initialFilters = { collection: "", kind: "", documentID: "", limit: "20" };

function databaseStatusLabel(status) {
  switch (status) {
    case "healthy": return "Healthy";
    case "degraded": return "Degraded";
    default: return "Unavailable";
  }
}

function databaseDriverLabel(driver) {
  switch (driver) {
    case "qdrant": return "Qdrant";
    case "chromem": return "chromem-go";
    default: return driver || "—";
  }
}

function databaseRecordKindLabel(kind) {
  switch (kind) {
    case "parent": return "Parent";
    case "summary": return "Summary";
    default: return "Child";
  }
}

function databaseRecordTitle(record) {
  const metadata = record.metadata && typeof record.metadata === "object" ? record.metadata : {};
  return metadata.filename || metadata.title || metadata.source_path || record.document_id || record.id || "Untitled record";
}

function DatabaseRecordIdentity({ label, value }) {
  return html`<div class="database-record-identity-item"><span>${label}</span><code>${value || "—"}</code></div>`;
}

function DatabaseRecordCard({ record, disabled, onDeleteRecord, onDeleteDocument }) {
  const kind = ["child", "parent", "summary"].includes(record.record_kind) ? record.record_kind : "child";
  return html`
    <article class=${`database-record-card ${kind}`}>
      <div class="database-record-card-heading">
        <div class="database-record-title">
          <div class="database-record-title-line">
            <span class=${`database-record-kind ${kind}`}>${databaseRecordKindLabel(kind)}</span>
            <strong>${databaseRecordTitle(record)}</strong>
          </div>
          <code>${record.id || "—"}</code>
        </div>
        <div class="database-record-actions">
          <button class="database-delete-button" type="button" disabled=${disabled || !record.id}
            onClick=${() => onDeleteRecord(record.id)}>Delete record</button>
          ${record.document_id && html`
            <button class="database-delete-document-button" type="button" disabled=${disabled}
              onClick=${() => onDeleteDocument(record.document_id)}>Delete document</button>
          `}
        </div>
      </div>
      <div class="database-record-identity">
        <${DatabaseRecordIdentity} label="Document ID" value=${record.document_id} />
        <${DatabaseRecordIdentity} label="Parent ID" value=${record.parent_id} />
        <${DatabaseRecordIdentity} label="Chunk ID" value=${record.chunk_id} />
      </div>
      ${record.content && html`
        <p class="database-record-preview">${record.content}</p>
        <details class="database-record-details"><summary>View full content</summary>
          <pre class="database-record-full-content">${record.content}</pre></details>
      `}
      ${record.metadata && Object.keys(record.metadata).length > 0
        && html`<${RawResponseDetails} value=${record.metadata} label="View metadata" />`}
    </article>
  `;
}

function DatabaseSummary({ data }) {
  const status = data?.status;
  return html`
    <div class="database-summary">
      <span class=${`database-dot${status ? ` ${status}` : ""}`}></span>
      <div><span>Storage status</span><strong>${data ? databaseStatusLabel(status) : "Checking"}</strong></div>
    </div>
    <dl class="database-grid">
      <div><dt>Driver</dt><dd>${databaseDriverLabel(data?.driver)}</dd></div>
      <div><dt>Collection</dt><dd>${data?.collection || "—"}</dd></div>
      <div><dt>Distance Metric</dt><dd>${data?.metric || "—"}</dd></div>
      <div><dt>Dimensions</dt><dd>${data?.dimensions ? numberFormatter.format(data.dimensions) : "—"}</dd></div>
      <div><dt>Points</dt><dd>${numberFormatter.format(data?.points_count ?? 0)}</dd></div>
      <div><dt>Indexed Vectors</dt><dd>${numberFormatter.format(data?.indexed_vectors_count ?? 0)}</dd></div>
      <div><dt>Segments</dt><dd>${numberFormatter.format(data?.segments_count ?? 0)}</dd></div>
      <div><dt>Checked</dt><dd>${formatDateTime(data?.checked_at)}</dd></div>
    </dl>
    ${data?.detail && html`<div class="database-detail">${data.detail}</div>`}
  `;
}

export function DatabaseManager({ active, collectionCatalog, onCollectionsRefresh }) {
  const dashboardLoaded = useRef(false);
  const statusRequestRef = useRef(0);
  const recordsLoadingRef = useRef(false);
  const [statusData, setStatusData] = useState(null);
  const [statusLoading, setStatusLoading] = useState(false);
  const [records, setRecords] = useState([]);
  const [recordsLoading, setRecordsLoading] = useState(false);
  const [recordsError, setRecordsError] = useState("");
  const [collection, setCollection] = useState("");
  const [nextCursor, setNextCursor] = useState("");
  const [cursor, setCursor] = useState("");
  const [cursorHistory, setCursorHistory] = useState([]);
  const [filters, setFilters] = useState(initialFilters);

  const loadStatus = useCallback(async (targetCollection = "") => {
    const requestID = statusRequestRef.current + 1;
    statusRequestRef.current = requestID;
    const selectedCollection = targetCollection.trim();
    setStatusLoading(true);
    setStatusData({ collection: selectedCollection });
    try {
      const parameters = new URLSearchParams();
      if (selectedCollection) parameters.set("collection", selectedCollection);
      const query = parameters.toString();
      const response = await fetch(`/api/v1/admin/database${query ? `?${query}` : ""}`);
      const data = await response.json();
      if (!response.ok) throw new Error(data?.error?.message || `HTTP ${response.status}`);
      if (requestID !== statusRequestRef.current) return;
      setStatusData(data);
    } catch (error) {
      if (requestID !== statusRequestRef.current) return;
      setStatusData({
        status: "unavailable",
        collection: selectedCollection,
        detail: `Status check failed: ${error.message}`,
      });
    } finally {
      if (requestID === statusRequestRef.current) setStatusLoading(false);
    }
  }, []);

  const loadRecords = useCallback(async (targetCursor, targetHistory, targetFilters) => {
    if (recordsLoadingRef.current) return;
    recordsLoadingRef.current = true;
    setRecordsLoading(true);
    setRecordsError("");
    setCursor(targetCursor);
    setCursorHistory(targetHistory);
    try {
      const parameters = new URLSearchParams({ limit: targetFilters.limit });
      if (targetFilters.collection.trim()) parameters.set("collection", targetFilters.collection.trim());
      if (targetFilters.kind.trim()) parameters.set("kind", targetFilters.kind.trim());
      if (targetFilters.documentID.trim()) parameters.set("document_id", targetFilters.documentID.trim());
      if (targetCursor) parameters.set("cursor", targetCursor);
      const response = await fetch(`/api/v1/admin/database/records?${parameters}`);
      const data = await response.json();
      if (!response.ok) throw new Error(data?.error?.message || `HTTP ${response.status}`);
      setRecords(Array.isArray(data.records) ? data.records : []);
      setCollection(data.collection || "");
      setNextCursor(data.next_cursor || "");
    } catch (error) {
      setRecords([]);
      setNextCursor("");
      setRecordsError(error.message);
    } finally {
      recordsLoadingRef.current = false;
      setRecordsLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!active || dashboardLoaded.current) return;
    dashboardLoaded.current = true;
    loadStatus();
    loadRecords("", [], initialFilters);
  }, [active, loadRecords, loadStatus]);

  const refreshDashboard = async () => {
    await Promise.all([loadStatus(filters.collection), loadRecords(cursor, cursorHistory, filters), onCollectionsRefresh()]);
  };

  const queryRecords = (event) => {
    event.preventDefault();
    Promise.all([loadStatus(filters.collection), loadRecords("", [], filters)]);
  };

  const resetFilters = () => {
    setFilters(initialFilters);
    loadStatus(initialFilters.collection);
    loadRecords("", [], initialFilters);
  };

  const selectCollection = (value) => {
    const nextFilters = { ...filters, collection: value };
    setFilters(nextFilters);
    loadStatus(value);
    loadRecords("", [], nextFilters);
  };

  const previousPage = () => {
    if (!cursorHistory.length || recordsLoading) return;
    const nextHistory = cursorHistory.slice(0, -1);
    loadRecords(cursorHistory.at(-1) || "", nextHistory, filters);
  };

  const nextPage = () => {
    if (!nextCursor || recordsLoading) return;
    loadRecords(nextCursor, [...cursorHistory, cursor], filters);
  };

  const deleteData = async (deletingDocument, value) => {
    const message = deletingDocument
      ? `Delete all vector and keyword records for document ${value}? The uploaded source file will remain.`
      : `Delete database record ${value}? This action cannot be undone.`;
    if (!window.confirm(message)) return;
    recordsLoadingRef.current = true;
    setRecordsLoading(true);
    setRecordsError("");
    try {
      const parameters = new URLSearchParams();
      if (collection) parameters.set("collection", collection);
      parameters.set(deletingDocument ? "document_id" : "id", value);
      const resource = deletingDocument ? "documents" : "records";
      const response = await fetch(`/api/v1/admin/database/${resource}?${parameters}`, { method: "DELETE" });
      if (!response.ok) {
        const data = await response.json().catch(() => undefined);
        throw new Error(data?.error?.message || `HTTP ${response.status}`);
      }
      recordsLoadingRef.current = false;
      setRecordsLoading(false);
      await Promise.all([loadStatus(collection), loadRecords("", [], filters)]);
    } catch (error) {
      setRecordsError(`Delete failed: ${error.message}`);
    } finally {
      recordsLoadingRef.current = false;
      setRecordsLoading(false);
    }
  };

  let recordContent;
  if (recordsLoading) recordContent = html`<div class="database-record-placeholder pending">Loading database records…</div>`;
  else if (recordsError) {
    recordContent = html`<div class="database-record-error"><strong>Could not load database records</strong><span>${recordsError}</span></div>`;
  } else if (!records.length) recordContent = html`<div class="database-record-placeholder">No records match the current filters.</div>`;
  else {
    recordContent = records.map((record) => html`
      <${DatabaseRecordCard} record=${record} disabled=${recordsLoading} key=${record.id}
        onDeleteRecord=${(value) => deleteData(false, value)} onDeleteDocument=${(value) => deleteData(true, value)} />
    `);
  }

  const refreshing = statusLoading || recordsLoading;
  return html`
    <section id="database-tab" class="tab-panel" role="tabpanel" aria-labelledby="database-tab-button" hidden=${!active}>
      <section class="workspace-section database-panel">
        <header class="panel-header"><h2>Storage overview</h2>
          <button class="secondary-button" type="button" disabled=${refreshing} onClick=${refreshDashboard}>${refreshing ? "Refreshing…" : "Refresh"}</button>
        </header>
        <div class="database-content">
          <${DatabaseSummary} data=${statusData} />
          <section class="database-records" aria-labelledby="database-records-title">
            <div class="database-records-heading">
              <div><h3 id="database-records-title">Records</h3><span>Child, parent, and summary vectors in the selected collection.</span></div>
              <span class="database-record-endpoint"><strong>GET</strong><code>/api/v1/admin/database/records</code></span>
            </div>
            <form class="database-record-toolbar" onSubmit=${queryRecords}>
              <label><span>Collection</span>
                <${CollectionSelect} catalog=${collectionCatalog} disabled=${recordsLoading} value=${filters.collection}
                  onChange=${selectCollection} /></label>
              <label><span>Record type</span>
                <select disabled=${recordsLoading} value=${filters.kind}
                  onChange=${(event) => setFilters((current) => ({ ...current, kind: event.currentTarget.value }))}>
                  <option value="">All types</option><option value="child">Child</option>
                  <option value="parent">Parent</option><option value="summary">Summary</option>
                </select></label>
              <label class="database-document-filter"><span>Document ID</span>
                <input type="text" autocomplete="off" placeholder="All documents" disabled=${recordsLoading}
                  value=${filters.documentID} onInput=${(event) => setFilters((current) => ({ ...current, documentID: event.currentTarget.value }))} /></label>
              <label><span>Page size</span>
                <select disabled=${recordsLoading} value=${filters.limit}
                  onChange=${(event) => setFilters((current) => ({ ...current, limit: event.currentTarget.value }))}>
                  <option value="20">20</option><option value="50">50</option><option value="100">100</option>
                </select></label>
              <div class="database-record-filter-actions">
                <button class="primary-button" type="submit" disabled=${recordsLoading}>Apply</button>
                <button class="tertiary-button" type="button" disabled=${recordsLoading} onClick=${resetFilters}>Reset</button>
              </div>
            </form>
            <div class="database-record-result-heading">
              <span>${recordsError
                ? "Load failed"
                : `${collectionLabel(collection)} · ${numberFormatter.format(records.length)} ${records.length === 1 ? "record" : "records"}`}</span>
              <span>Page ${numberFormatter.format(cursorHistory.length + 1)}</span>
            </div>
            <div id="database-record-content" class="database-record-content" aria-live="polite">${recordContent}</div>
            <div class="database-record-pagination">
              <button class="secondary-button" type="button" disabled=${recordsLoading || cursorHistory.length === 0} onClick=${previousPage}>Previous</button>
              <button class="secondary-button" type="button" disabled=${recordsLoading || !nextCursor} onClick=${nextPage}>Next</button>
            </div>
          </section>
        </div>
      </section>
    </section>
  `;
}
