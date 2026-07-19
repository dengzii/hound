import { html, useState } from "../ui.js";
import { formatDateTime, formatDecimal, numberFormatter } from "../utils.js";
import { ErrorResponse, Placeholder, RawResponse, RawResponseDetails, ResponseStat, StatusBadge } from "./common.js";

const maxVisibleSearchResults = 50;
const maxVisibleEvidence = 10;

function hasValues(value) {
  return value && typeof value === "object" && Object.keys(value).length > 0;
}

function formatLabel(value) {
  if (!value) return "—";
  return String(value).replaceAll("_", " ").replace(/\b\w/g, (letter) => letter.toUpperCase());
}

function scoreLabel(value) {
  return Number.isFinite(Number(value)) ? formatDecimal(value) : "—";
}

function textPreview(value, limit = 760) {
  const text = String(value || "").trim();
  return text.length > limit ? `${text.slice(0, limit).trimEnd()}…` : text;
}

function ResponseSummary({ items }) {
  return html`
    <div class="response-summary">
      ${items.map((item) => html`<${ResponseStat} key=${item.label} label=${item.label} value=${item.value} />`)}
    </div>
  `;
}

function ResponseDisclosure({ title, hint, children }) {
  const [open, setOpen] = useState(false);
  return html`
    <details class="response-disclosure" onToggle=${(event) => setOpen(event.currentTarget.open)}>
      <summary><span>${title}</span>${hint && html`<small>${hint}</small>`}</summary>
      ${open && html`<div class="response-disclosure-content">${children}</div>`}
    </details>
  `;
}

function DetailGrid({ items }) {
  const visibleItems = items.filter((item) => item.value !== undefined && item.value !== null && item.value !== "");
  if (!visibleItems.length) return null;
  return html`
    <dl class="response-detail-grid">
      ${visibleItems.map((item) => html`
        <div key=${item.label}><dt>${item.label}</dt><dd class=${item.code ? "code" : ""}>${item.value}</dd></div>
      `)}
    </dl>
  `;
}

function HealthResponse({ data }) {
  const status = data?.status || "ok";
  return html`
    <div class="structured-response compact-response">
      <div class="response-hero success">
        <span class="response-hero-mark">✓</span>
        <div><strong>${formatLabel(status)}</strong><p>The service responded successfully.</p></div>
      </div>
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function IngestionResponse({ data }) {
  const task = data?.task;
  if (!task || typeof task !== "object") return html`<${RawResponse} value=${data ?? "No response body"} />`;
  const status = task.status || "queued";
  const documentIDs = Array.isArray(task.document_ids) ? task.document_ids : [];
  const documentTitles = Array.isArray(task.document_titles) ? task.document_titles : [];
  return html`
    <div class="structured-response">
      <div class="response-hero">
        <span class="response-hero-mark">✓</span>
        <div><strong>Ingestion task accepted</strong><p>Processing continues asynchronously in the ingestion queue.</p></div>
        <${StatusBadge} label=${formatLabel(status)} state=${status === "failed" ? "error" : status === "completed" ? "success" : "pending"} />
      </div>
      <${ResponseSummary} items=${[
        { label: "Documents", value: numberFormatter.format(task.document_count ?? 0) },
        { label: "Collection", value: task.collection || "—" },
        { label: "Progress", value: `${numberFormatter.format(task.processed_documents ?? 0)} / ${numberFormatter.format(task.document_count ?? 0)}` },
      ]} />
      <div class="result-identity"><span>Task ID</span><code>${task.id || "—"}</code></div>
      <${ResponseDisclosure} title="Task details" hint="Progress, document IDs, and timestamps">
        <${DetailGrid} items=${[
          { label: "Created", value: formatDateTime(task.created_at) },
          { label: "Started", value: formatDateTime(task.started_at) },
          { label: "Finished", value: formatDateTime(task.finished_at) },
          { label: "Parent chunks", value: numberFormatter.format(task.created_parents ?? 0) },
          { label: "Child chunks", value: numberFormatter.format(task.created_chunks ?? 0) },
          { label: "Summaries", value: numberFormatter.format(task.created_summaries ?? 0) },
        ]} />
        ${(documentTitles.length > 0 || documentIDs.length > 0) && html`
          <div class="response-token-list">
            ${(documentTitles.length ? documentTitles : documentIDs).map((value, index) => html`<span key=${`${value}-${index}`}>${value}</span>`)}
          </div>
        `}
        ${task.error && html`<div class="response-inline-error">${task.error}</div>`}
      </${ResponseDisclosure}>
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function SearchHitDetails({ hit }) {
  const evidence = Array.isArray(hit.evidence) ? hit.evidence : [];
  const visibleEvidence = evidence.slice(0, maxVisibleEvidence);
  return html`
    <${ResponseDisclosure} title="Evidence and metadata" hint=${`${evidence.length} evidence ${evidence.length === 1 ? "item" : "items"}`}>
      <${DetailGrid} items=${[
        { label: "Result ID", value: hit.id, code: true },
        { label: "Document ID", value: hit.document_id, code: true },
        { label: "Parent ID", value: hit.parent_id, code: true },
        { label: "Chunk ID", value: hit.chunk_id, code: true },
        { label: "URI", value: hit.uri, code: true },
      ]} />
      ${visibleEvidence.length > 0 && html`
        <div class="evidence-list">
          ${visibleEvidence.map((item, index) => html`
            <article class="evidence-item" key=${item.id || index}>
              <div><strong>Evidence ${index + 1}</strong><span>Score ${scoreLabel(item.score)}</span></div>
              <p>${item.content || "No evidence content"}</p>
              <${DetailGrid} items=${[
                { label: "Chunk ID", value: item.chunk_id, code: true },
                { label: "Character range", value: Number.isFinite(item.start) && Number.isFinite(item.end) ? `${item.start}–${item.end}` : "" },
              ]} />
              ${hasValues(item.metadata) && html`<${RawResponseDetails} value=${item.metadata} label="Evidence metadata" />`}
            </article>
          `)}
        </div>
      `}
      ${evidence.length > visibleEvidence.length && html`
        <p class="response-list-limit">Showing the first ${maxVisibleEvidence} evidence items. Open raw response for the complete result.</p>
      `}
      ${hasValues(hit.metadata) && html`<${RawResponseDetails} value=${hit.metadata} label="Result metadata" />`}
    </${ResponseDisclosure}>
  `;
}

function SearchResponse({ data }) {
  const hits = Array.isArray(data?.hits) ? data.hits : [];
  const visibleHits = hits.slice(0, maxVisibleSearchResults);
  return html`
    <div class="structured-response">
      <${ResponseSummary} items=${[
        { label: "Mode", value: formatLabel(data?.mode || "vector") },
        { label: "Results", value: numberFormatter.format(hits.length) },
        { label: "Top Score", value: hits.length ? scoreLabel(hits[0].score) : "—" },
      ]} />
      <div class="result-section-heading"><strong>Search results</strong><span>Parent content with matched child evidence</span></div>
      ${hits.length ? html`
        <div class="search-result-list">
          ${visibleHits.map((hit, index) => {
            const title = hit.metadata?.title || hit.metadata?.filename || hit.document_id || hit.id || `Result ${index + 1}`;
            const evidence = Array.isArray(hit.evidence) ? hit.evidence : [];
            return html`
              <article class="search-result-item" key=${hit.id || index}>
                <div class="search-result-heading">
                  <span class="rank-badge">${index + 1}</span>
                  <div><strong>${title}</strong><span>${evidence.length} evidence ${evidence.length === 1 ? "item" : "items"}</span></div>
                  <span class="score-badge">Score ${scoreLabel(hit.score)}</span>
                </div>
                <p class="search-result-content">${hit.content || "No result content"}</p>
                <${SearchHitDetails} hit=${hit} />
              </article>
            `;
          })}
        </div>
        ${hits.length > visibleHits.length && html`
          <p class="response-list-limit">Showing the first ${maxVisibleSearchResults} results. Open raw response for the complete result.</p>
        `}
      ` : html`<div class="response-empty">No matching results.</div>`}
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function EmbeddingResponse({ data, requestPayload }) {
  const embeddings = Array.isArray(data?.embeddings) ? data.embeddings : [];
  return html`
    <div class="structured-response">
      <${ResponseSummary} items=${[
        { label: "Model", value: data?.model || "—" },
        { label: "Dimensions", value: numberFormatter.format(data?.dimensions ?? 0) },
        { label: "Embeddings", value: numberFormatter.format(embeddings.length) },
      ]} />
      <div class="result-section-heading"><strong>Inputs</strong><span>Vector values are collapsed by default</span></div>
      <div class="embedding-result-list">
        ${embeddings.map((embedding, resultIndex) => {
          const vector = Array.isArray(embedding.vector) ? embedding.vector : [];
          const preview = vector.slice(0, 12).map((value) => formatDecimal(value)).join(", ");
          const source = requestPayload?.inputs?.[embedding.index ?? resultIndex];
          return html`
            <article class="embedding-result-item" key=${embedding.index ?? resultIndex}>
              <div class="embedding-result-heading">
                <strong>Input
                  ${Number(embedding.index ?? resultIndex) + 1}</strong><span>${numberFormatter.format(vector.length)} dimensions</span>
              </div>
              <p class="embedding-source-text">${source || "Input text unavailable"}</p>
              <${ResponseDisclosure} title="Vector preview" hint="First 12 values">
                <code class="vector-preview">[${preview}${vector.length > 12 ? ", …" : ""}]</code>
              </${ResponseDisclosure}>
            </article>
          `;
        })}
      </div>
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function RerankResponse({ data }) {
  const results = Array.isArray(data?.results) ? data.results : [];
  return html`
    <div class="structured-response">
      <${ResponseSummary} items=${[
        { label: "Model", value: data?.model || "—" },
        { label: "Results", value: numberFormatter.format(results.length) },
        { label: "Top Score", value: results.length ? scoreLabel(results[0].score) : "—" },
      ]} />
      <div class="result-section-heading"><strong>Ranked results</strong><span>Ordered by relevance</span></div>
      <div class="rerank-result-list">
        ${results.map((result, rank) => {
          const documentValue = result.document ?? {};
          return html`
            <article class="rerank-result-item" key=${result.index ?? rank}>
              <span class="rank-badge">${rank + 1}</span>
              <div class="ranked-document">
                <div class="ranked-document-heading">
                  <div class="ranked-document-identity">
                    <strong>${documentValue.id || `Document ${result.index ?? rank}`}</strong>
                    <span>Source index ${result.index ?? "—"}</span>
                  </div>
                  <span class="score-badge">Score ${scoreLabel(result.score)}</span>
                </div>
                <p class="ranked-document-content">${documentValue.content || "No document content"}</p>
                ${hasValues(documentValue.metadata)
                  && html`<${RawResponseDetails} value=${documentValue.metadata} label="Document metadata" />`}
              </div>
            </article>
          `;
        })}
      </div>
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function WebResultList({ results }) {
  if (!results.length) return html`<div class="response-empty">No results returned.</div>`;
  return html`
    <div class="web-result-list">
      ${results.map((result, index) => html`
        <article class="web-result-item" key=${result.url || index}>
          <div class="web-result-heading">
            <span class="rank-badge">${index + 1}</span>
            <div><strong>${result.title || result.url || `Result ${index + 1}`}</strong><a href=${result.url} target="_blank" rel="noreferrer">${result.url || "No URL"}</a></div>
            ${Number(result.score) > 0 && html`<span class="score-badge">Score ${scoreLabel(result.score)}</span>`}
          </div>
          ${result.snippet && html`<p>${result.snippet}</p>`}
          ${hasValues(result.metadata) && html`<${RawResponseDetails} value=${result.metadata} label="Result metadata" />`}
        </article>
      `)}
    </div>
  `;
}

function WebSearchResponse({ data }) {
  const results = Array.isArray(data?.results) ? data.results : [];
  return html`
    <div class="structured-response">
      <${ResponseSummary} items=${[
        { label: "Results", value: numberFormatter.format(results.length) },
        { label: "Top Score", value: results.length ? scoreLabel(results[0].score) : "—" },
      ]} />
      <${WebResultList} results=${results} />
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function ResourceResponse({ data, traceID }) {
  const resource = data?.resource;
  if (!resource || typeof resource !== "object") return html`<${RawResponse} value=${data ?? "No response body"} />`;
  const content = String(resource.content || "");
  return html`
    <div class="structured-response">
      <${ResponseSummary} items=${[
        { label: "Status", value: resource.status_code || "—" },
        { label: "Content Type", value: resource.content_type || "—" },
        { label: "Characters", value: numberFormatter.format(content.length) },
      ]} />
      <div class="resource-heading"><strong>${resource.title || "Fetched resource"}</strong><a href=${resource.url} target="_blank" rel="noreferrer">${resource.url || "No URL"}</a></div>
      ${content && html`<div class="resource-content-preview">${textPreview(content)}</div>`}
      <${ResponseDisclosure} title="Resource details" hint="Full content, metadata, and trace information">
        <${DetailGrid} items=${[
          { label: "Trace ID", value: traceID, code: true },
          { label: "URL", value: resource.url, code: true },
        ]} />
        ${content && html`<pre class="resource-full-content">${content}</pre>`}
        ${hasValues(resource.metadata) && html`<${RawResponseDetails} value=${resource.metadata} label="Resource metadata" />`}
      </${ResponseDisclosure}>
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function AgenticSearchResponse({ data }) {
  const sources = Array.isArray(data?.sources) ? data.sources : [];
  return html`
    <div class="structured-response">
      <${ResponseSummary} items=${[
        { label: "Sources", value: numberFormatter.format(sources.length) },
        { label: "Trace", value: data?.trace_id || "—" },
      ]} />
      <section class="answer-card"><span>Answer</span><p>${data?.answer || "No answer returned."}</p></section>
      ${sources.length > 0 && html`
        <div class="result-section-heading"><strong>Sources</strong><span>Evidence used by the agent</span></div>
        <${WebResultList} results=${sources} />
      `}
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function GenericResponse({ data }) {
  const entries = data && typeof data === "object"
    ? Object.entries(data).filter(([, value]) => ["string", "number", "boolean"].includes(typeof value)).slice(0, 3)
    : [];
  if (!entries.length) return html`<${RawResponse} value=${data ?? "No response body"} />`;
  return html`
    <div class="structured-response compact-response">
      <${ResponseSummary} items=${entries.map(([key, value]) => ({ label: formatLabel(key), value: String(value) }))} />
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

export function ApiResponseContent({ view }) {
  if (view.kind === "placeholder") {
    return html`<${Placeholder} className="response-placeholder" message=${view.message} pending=${view.pending} />`;
  }
  if (view.kind === "error") return html`<${ErrorResponse} value=${view.value} fallbackMessage=${view.fallbackMessage} />`;
  if (view.parsed === undefined) return html`<${RawResponse} value=${view.raw || "No response body"} />`;

  switch (view.endpoint.id) {
    case "health":
    case "readiness":
      return html`<${HealthResponse} data=${view.parsed} />`;
    case "documents":
      return html`<${IngestionResponse} data=${view.parsed} />`;
    case "search":
    case "hybrid-search":
      return html`<${SearchResponse} data=${view.parsed} />`;
    case "embeddings":
      return html`<${EmbeddingResponse} data=${view.parsed} requestPayload=${view.requestPayload} />`;
    case "rerank":
      return html`<${RerankResponse} data=${view.parsed} />`;
    case "web-search":
      return html`<${WebSearchResponse} data=${view.parsed} />`;
    case "web-fetch":
      return html`<${ResourceResponse} data=${view.parsed} />`;
    case "agentic-search":
      return html`<${AgenticSearchResponse} data=${view.parsed} />`;
    case "agentic-fetch":
      return html`<${ResourceResponse} data=${view.parsed} traceID=${view.parsed?.trace_id} />`;
    default:
      return html`<${GenericResponse} data=${view.parsed} />`;
  }
}
