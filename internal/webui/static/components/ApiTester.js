import { chunkingDefaultsForDocumentType, endpoints, fieldHelp, fieldLabel, optionSets } from "../endpoints.js";
import { html, useEffect, useRef, useState } from "../ui.js";
import { cloneValue, compactPayload, FormError, readResponse } from "../utils.js";
import { ApiResponseContent } from "./ApiResponse.js";
import { CollectionSelect, Placeholder, StatusBadge } from "./common.js";

const numericKeys = new Set([
  "top_k", "hnsw_ef", "min_score", "evidence_limit", "vector_weight", "keyword_weight", "max_steps",
  "size", "overlap", "parent_size", "max_tokens", "file_size", "page",
]);
const integerKeys = new Set(["top_k", "hnsw_ef", "evidence_limit", "max_steps", "size", "overlap", "parent_size", "max_tokens", "file_size", "page"]);
const defaultPlaceholders = {
  content_sha256: "Not provided",
  file_size: "Unknown",
  filename: "Not specified",
  hnsw_ef: "Server default",
  instruction: "No override",
  instructions: "No additional instructions",
  max_tokens: "No token limit",
  min_score: "No minimum",
  model: "Configured model",
  page: "Not specified",
  path: "Not specified",
  region: "Provider default",
  section: "Not specified",
  uri: "Not specified",
};

function readPath(root, path) {
  return path.reduce((value, segment) => value?.[segment], root);
}

function updatePath(root, path, value) {
  if (!path.length) return value;
  const next = Array.isArray(root) ? root.slice() : { ...root };
  let source = root;
  let target = next;
  path.slice(0, -1).forEach((segment) => {
    const child = source?.[segment];
    const cloned = Array.isArray(child) ? child.slice() : { ...(child || {}) };
    target[segment] = cloned;
    source = child;
    target = cloned;
  });
  target[path[path.length - 1]] = value;
  return next;
}

function usesChunkingDefaults(chunking, defaults) {
  return ["size", "overlap", "parent_size"].every((key) => chunking?.[key] === defaults[key] || chunking?.[key] === "");
}

function parseJSONFields(value, validate, path = []) {
  if (Array.isArray(value)) {
    value.forEach((item, index) => parseJSONFields(item, validate, [...path, index]));
    return;
  }
  if (!value || typeof value !== "object") return;
  Object.entries(value).forEach(([key, item]) => {
    const fieldPath = [...path, key];
    if (["metadata", "filter"].includes(key) && typeof item === "string") {
      const rawValue = item.trim();
      if (!rawValue) {
        value[key] = {};
        return;
      }
      try {
        const parsed = JSON.parse(rawValue);
        if (!parsed || Array.isArray(parsed) || typeof parsed !== "object") throw new Error("must be a JSON object");
        value[key] = parsed;
      } catch (error) {
        if (validate) throw new FormError(`${fieldLabel(key)} is invalid: ${error.message}`, fieldPath);
      }
      return;
    }
    parseJSONFields(item, validate, fieldPath);
  });
}

function requireText(value, label, path) {
  if (typeof value !== "string" || !value.trim()) throw new FormError(`${label} is required.`, path);
}

function validateNumber(value, label, path, options = {}) {
  if (value === undefined) return;
  if (!Number.isFinite(value)
    || (options.integer && !Number.isInteger(value))
    || (options.min !== undefined && value < options.min)
    || (options.max !== undefined && value > options.max)) {
    const range = options.min !== undefined && options.max !== undefined
      ? `between ${options.min} and ${options.max}`
      : options.min !== undefined ? `at least ${options.min}` : "within the valid range";
    throw new FormError(`${label} must be ${options.integer ? "an integer" : "a number"} ${range}.`, path);
  }
}

function validateURL(value, label, path) {
  requireText(value, label, path);
  try {
    const parsed = new URL(value);
    if (!["http:", "https:"].includes(parsed.protocol)) throw new Error("unsupported protocol");
  } catch {
    throw new FormError(`${label} must be a valid HTTP or HTTPS URL.`, path);
  }
}

function validateSearchFields(payload) {
  requireText(payload.query, "Query", ["query"]);
  validateNumber(payload.top_k, "Top K", ["top_k"], { integer: true, min: 1, max: 100 });
  validateNumber(payload.hnsw_ef, "HNSW EF", ["hnsw_ef"], { integer: true, min: 1 });
  validateNumber(payload.min_score, "Minimum score", ["min_score"]);
  validateNumber(payload.evidence_limit, "Evidence limit", ["evidence_limit"], { integer: true, min: 1, max: 20 });
}

function validateRequestPayload(payload, endpointID) {
  switch (endpointID) {
    case "documents": {
      if (!Array.isArray(payload.documents) || !payload.documents.length) throw new FormError("At least one document is required.");
      const documentIDs = new Set();
      payload.documents.forEach((documentValue, index) => {
        requireText(documentValue.content, `Document ${index + 1} content`, ["documents", index, "content"]);
        if (documentValue.id) {
          if (documentIDs.has(documentValue.id)) {
            throw new FormError(`Document ID “${documentValue.id}” is duplicated.`, ["documents", index, "id"]);
          }
          documentIDs.add(documentValue.id);
        }
        validateNumber(documentValue.source?.file_size, "File size", ["documents", index, "source", "file_size"], { integer: true, min: 0 });
        validateNumber(documentValue.source?.page, "Page", ["documents", index, "source", "page"], { integer: true, min: 1 });
        if (documentValue.source?.content_sha256 && !/^[0-9a-f]{64}$/i.test(documentValue.source.content_sha256)) {
          throw new FormError("Content SHA-256 must be a 64-character hexadecimal string.", ["documents", index, "source", "content_sha256"]);
        }
      });
      validateNumber(payload.chunking?.size, "Chunk size", ["chunking", "size"], { integer: true, min: 1 });
      validateNumber(payload.chunking?.overlap, "Chunk overlap", ["chunking", "overlap"], { integer: true, min: 0 });
      validateNumber(payload.chunking?.parent_size, "Parent size", ["chunking", "parent_size"], { integer: true, min: 1 });
      validateNumber(payload.chunking?.max_tokens, "Maximum tokens", ["chunking", "max_tokens"], { integer: true, min: 1 });
      if (payload.chunking?.size !== undefined && payload.chunking?.overlap >= payload.chunking.size) {
        throw new FormError("Chunk overlap must be smaller than chunk size.", ["chunking", "overlap"]);
      }
      if (payload.chunking?.size !== undefined && payload.chunking?.parent_size !== undefined
        && payload.chunking.parent_size < payload.chunking.size) {
        throw new FormError("Parent size must be at least the chunk size.", ["chunking", "parent_size"]);
      }
      break;
    }
    case "search":
      validateSearchFields(payload);
      break;
    case "query-understanding":
      requireText(payload.query, "Query", ["query"]);
      break;
    case "hybrid-search":
      validateSearchFields(payload);
      validateNumber(payload.vector_weight, "Vector weight", ["vector_weight"], { min: 0 });
      validateNumber(payload.keyword_weight, "Keyword weight", ["keyword_weight"], { min: 0 });
      if ((payload.vector_weight ?? 0) === 0 && (payload.keyword_weight ?? 0) === 0) {
        throw new FormError("Vector weight or keyword weight must be greater than zero.", ["vector_weight"]);
      }
      break;
    case "embeddings":
      if (!Array.isArray(payload.inputs) || !payload.inputs.length) throw new FormError("At least one input is required.");
      payload.inputs.forEach((input, index) => requireText(input, `Input ${index + 1}`, ["inputs", index]));
      break;
    case "rerank": {
      requireText(payload.query, "Query", ["query"]);
      if (!Array.isArray(payload.documents) || !payload.documents.length) throw new FormError("At least one candidate document is required.");
      const documentIDs = new Set();
      payload.documents.forEach((documentValue, index) => {
        requireText(documentValue.id, `Candidate ${index + 1} ID`, ["documents", index, "id"]);
        requireText(documentValue.content, `Candidate ${index + 1} content`, ["documents", index, "content"]);
        if (documentIDs.has(documentValue.id)) throw new FormError(`Document ID “${documentValue.id}” is duplicated.`, ["documents", index, "id"]);
        documentIDs.add(documentValue.id);
      });
      validateNumber(payload.top_k, "Top K", ["top_k"], { integer: true, min: 1, max: payload.documents.length });
      break;
    }
    case "web-search":
      requireText(payload.query, "Query", ["query"]);
      validateNumber(payload.top_k, "Top K", ["top_k"], { integer: true, min: 1 });
      break;
    case "web-fetch":
      validateURL(payload.url, "URL", ["url"]);
      break;
    case "agentic-search":
      requireText(payload.query, "Query", ["query"]);
      validateNumber(payload.max_steps, "Maximum steps", ["max_steps"], { integer: true, min: 1 });
      break;
    case "agentic-fetch":
      validateURL(payload.url, "URL", ["url"]);
      validateNumber(payload.max_steps, "Maximum steps", ["max_steps"], { integer: true, min: 1 });
      break;
  }
}

function buildRequestPayload(formValue, endpoint, validate = false) {
  if (endpoint.body === null) return undefined;
  const state = cloneValue(formValue);
  parseJSONFields(state, validate);
  const payload = compactPayload(state);
  if (validate) validateRequestPayload(payload, endpoint.id);
  return payload;
}

function RequestControl({ fieldKey, value, path, collectionCatalog, onChange }) {
  const encodedPath = JSON.stringify(path);
  const help = fieldHelp(fieldKey);
  const placeholder = defaultPlaceholders[fieldKey];
  const wide = ["query", "content", "instruction", "instructions", "input_text"].includes(fieldKey) ? "wide-field" : "";
  if (fieldKey === "collection") {
    return html`
      <label class=${wide}>
        <span>${fieldLabel(fieldKey)}</span>
        <${CollectionSelect} catalog=${collectionCatalog} value=${value} dataPath=${encodedPath}
          onChange=${(nextValue) => onChange(path, nextValue)} />
        ${help && html`<small>${help}</small>`}
      </label>
    `;
  }
  if (typeof value === "boolean") {
    return html`
      <label class="toggle-field">
        <span>${fieldLabel(fieldKey)}</span>
        <input type="checkbox" checked=${value} data-path=${encodedPath}
          onChange=${(event) => onChange(path, event.currentTarget.checked)} />
        ${help && html`<small>${help}</small>`}
      </label>
    `;
  }
  if (optionSets[fieldKey]) {
    return html`
      <label class=${wide}>
        <span>${fieldLabel(fieldKey)}</span>
        <select value=${value ?? ""} data-path=${encodedPath}
          onChange=${(event) => onChange(path, event.currentTarget.value)}>
          ${optionSets[fieldKey].map(([optionValue, label]) => html`
            <option value=${optionValue} key=${optionValue}>${label}</option>
          `)}
        </select>
        ${help && html`<small>${help}</small>`}
      </label>
    `;
  }
  if (numericKeys.has(fieldKey) || typeof value === "number") {
    const minimum = ["top_k", "hnsw_ef", "evidence_limit", "max_steps", "size", "parent_size", "max_tokens", "page"].includes(fieldKey)
      ? 1 : ["vector_weight", "keyword_weight", "overlap", "file_size"].includes(fieldKey) ? 0 : undefined;
    return html`
      <label class=${wide}>
        <span>${fieldLabel(fieldKey)}</span>
        <input type="number" value=${value ?? ""} step=${integerKeys.has(fieldKey) ? "1" : "0.01"}
          min=${minimum} max=${fieldKey === "top_k" ? 100 : fieldKey === "evidence_limit" ? 20 : undefined}
          inputMode="decimal" placeholder=${placeholder} data-path=${encodedPath}
          onInput=${(event) => onChange(path, event.currentTarget.value.trim() === "" ? "" : Number(event.currentTarget.value))} />
        ${help && html`<small>${help}</small>`}
      </label>
    `;
  }
  const multiline = ["query", "content", "instruction", "instructions"].includes(fieldKey);
  return html`
    <label class=${wide}>
      <span>${fieldLabel(fieldKey)}</span>
      ${multiline
        ? html`<textarea rows=${fieldKey === "content" ? 4 : 3} value=${value ?? ""} data-path=${encodedPath}
            placeholder=${placeholder}
            onInput=${(event) => onChange(path, event.currentTarget.value)}></textarea>`
        : html`<input type=${fieldKey === "url" ? "url" : "text"} autocomplete="off" value=${value ?? ""}
            placeholder=${placeholder} data-path=${encodedPath}
            onInput=${(event) => onChange(path, event.currentTarget.value)} />`}
      ${help && html`<small>${help}</small>`}
    </label>
  `;
}

function JSONControl({ fieldKey, value, path, onChange }) {
  const text = typeof value === "string" ? value : value ? JSON.stringify(value, null, 2) : "";
  return html`
    <label class="wide-field json-field">
      <span>${fieldLabel(fieldKey)}</span>
      <textarea rows="4" spellcheck="false" value=${text} data-path=${JSON.stringify(path)}
        onInput=${(event) => onChange(path, event.currentTarget.value)}></textarea>
      ${fieldHelp(fieldKey) && html`<small>${fieldHelp(fieldKey)}</small>`}
    </label>
  `;
}

function RequestObjectFields({ value, path = [], endpointID, collectionCatalog, onChange, onArrayAction }) {
  return html`
    <div class="form-grid">
      ${Object.entries(value).map(([fieldKey, item]) => html`
        <${RequestField} key=${fieldKey} fieldKey=${fieldKey} value=${item} path=${[...path, fieldKey]}
          endpointID=${endpointID} collectionCatalog=${collectionCatalog}
          onChange=${onChange} onArrayAction=${onArrayAction} />
      `)}
    </div>
  `;
}

function ArrayField({ fieldKey, items, path, endpointID, collectionCatalog, onChange, onArrayAction }) {
  return html`
    <div class="repeater-section">
      <div class="repeater-heading">
        <div><strong>${fieldLabel(fieldKey)}</strong><span>${items.length} ${items.length === 1 ? "item" : "items"}</span></div>
        <button class="tertiary-button" type="button" onClick=${() => onArrayAction("add", path)}>Add</button>
      </div>
      <div class="repeater-list">
        ${items.map((item, index) => html`
          <div class="repeater-item" key=${index}>
            <div class="repeater-item-heading">
              <strong class="repeater-item-title">${fieldLabel(fieldKey)} ${index + 1}</strong>
              <button class="remove-item-button" type="button" disabled=${items.length === 1}
                onClick=${() => onArrayAction("remove", path, index)}>Remove</button>
            </div>
            ${item && typeof item === "object"
              ? html`<${RequestField} fieldKey=${String(index)} value=${item} path=${[...path, index]}
                  endpointID=${endpointID} collectionCatalog=${collectionCatalog}
                  onChange=${onChange} onArrayAction=${onArrayAction} />`
              : html`<${RequestControl} fieldKey=${fieldKey === "inputs" ? "input_text" : fieldKey}
                  value=${item} path=${[...path, index]} collectionCatalog=${collectionCatalog} onChange=${onChange} />`}
          </div>
        `)}
      </div>
    </div>
  `;
}

function RequestField({ fieldKey, value, path, endpointID, collectionCatalog, onChange, onArrayAction }) {
  if (["metadata", "filter"].includes(fieldKey)) {
    return html`<${JSONControl} fieldKey=${fieldKey} value=${value} path=${path} onChange=${onChange} />`;
  }
  if (Array.isArray(value)) {
    return html`<${ArrayField} fieldKey=${fieldKey} items=${value} path=${path} endpointID=${endpointID}
      collectionCatalog=${collectionCatalog} onChange=${onChange} onArrayAction=${onArrayAction} />`;
  }
  if (value && typeof value === "object") {
    if (/^\d+$/.test(fieldKey)) {
      return html`<${RequestObjectFields} value=${value} path=${path} endpointID=${endpointID}
        collectionCatalog=${collectionCatalog} onChange=${onChange} onArrayAction=${onArrayAction} />`;
    }
    return html`
      <section class="form-subsection">
        <strong class="form-subsection-title">${fieldLabel(fieldKey)}</strong>
        <${RequestObjectFields} value=${value} path=${path} endpointID=${endpointID}
          collectionCatalog=${collectionCatalog} onChange=${onChange} onArrayAction=${onArrayAction} />
      </section>
    `;
  }
  return html`<${RequestControl} fieldKey=${fieldKey} value=${value} path=${path}
    collectionCatalog=${collectionCatalog} onChange=${onChange} />`;
}

export function ApiTester({ active, collectionCatalog, onQueueStale, onCollectionsStale }) {
  const drafts = useRef(new Map());
  const [selectedID, setSelectedID] = useState("documents");
  const selectedEndpoint = endpoints.find((endpoint) => endpoint.id === selectedID) ?? endpoints[0];
  const [formValue, setFormValue] = useState(() => cloneValue(selectedEndpoint.body));
  const [pending, setPending] = useState(false);
  const [status, setStatus] = useState({ label: "Not sent", state: "neutral" });
  const [responseView, setResponseView] = useState({ kind: "placeholder", message: "Configure the request, then send it." });

  const updateField = (path, value) => {
    setFormValue((current) => {
      const next = updatePath(current, path, value);
      if (selectedID === "documents" && path.length === 1 && path[0] === "collection" && value) next.document_type = "";
      if (selectedID === "documents" && path.length === 1 && path[0] === "document_type" && value) {
        next.collection = "";
        const currentDefaults = chunkingDefaultsForDocumentType(current.document_type);
        if (usesChunkingDefaults(current.chunking, currentDefaults)) {
          next.chunking = { ...next.chunking, ...chunkingDefaultsForDocumentType(value) };
        }
      }
      drafts.current.set(selectedID, next);
      return next;
    });
  };

  const mutateArray = (action, path, index) => {
    setFormValue((current) => {
      const next = cloneValue(current);
      const arrayValue = readPath(next, path);
      if (!Array.isArray(arrayValue)) return current;
      if (action === "add") {
        if (path.at(-1) === "inputs") arrayValue.push("");
        else if (selectedID === "documents") {
          arrayValue.push({
            id: "", title: "", uri: "", mime_type: "text/plain", content: "",
            source: { type: "document", uri: "", path: "", filename: "", file_size: "", content_sha256: "", page: "", section: "" },
            metadata: {},
          });
        } else if (selectedID === "rerank") {
          const nextNumber = arrayValue.length + 1;
          arrayValue.push({ id: `doc-${String(nextNumber).padStart(3, "0")}`, content: "", metadata: {} });
        }
      } else if (action === "remove" && arrayValue.length > 1) arrayValue.splice(index, 1);
      drafts.current.set(selectedID, cloneValue(next));
      return next;
    });
  };

  const selectEndpoint = (endpointID) => {
    if (pending || endpointID === selectedID) return;
    drafts.current.set(selectedID, cloneValue(formValue));
    const endpoint = endpoints.find((item) => item.id === endpointID) ?? endpoints[0];
    setSelectedID(endpoint.id);
    setFormValue(cloneValue(drafts.current.get(endpoint.id) ?? endpoint.body));
    setStatus({ label: "Not sent", state: "neutral" });
    setResponseView({ kind: "placeholder", message: "Configure the request, then send it." });
  };

  const resetRequest = () => {
    if (pending) return;
    drafts.current.delete(selectedID);
    setFormValue(cloneValue(selectedEndpoint.body));
    setStatus({ label: "Not sent", state: "neutral" });
    setResponseView({ kind: "placeholder", message: "Configure the request, then send it." });
  };

  const focusField = (path) => {
    if (!path) return;
    const encoded = JSON.stringify(path);
    const field = [...document.querySelectorAll("#request-fields [data-path]")]
      .find((element) => element.dataset.path === encoded);
    field?.focus();
  };

  const executeRequest = async (event) => {
    event.preventDefault();
    let payload;
    try {
      payload = buildRequestPayload(formValue, selectedEndpoint, true);
    } catch (error) {
      setStatus({ label: "Invalid request", state: "error" });
      setResponseView({ kind: "error", value: { error: { code: "invalid_request", message: error.message } } });
      focusField(error.field);
      return;
    }

    const endpoint = selectedEndpoint;
    setPending(true);
    setStatus({ label: "Sending", state: "pending" });
    setResponseView({ kind: "placeholder", message: "Waiting for the service response…", pending: true });
    const startedAt = performance.now();
    try {
      const options = { method: endpoint.method, headers: {} };
      if (payload !== undefined) {
        options.headers["Content-Type"] = "application/json";
        options.body = JSON.stringify(payload);
      }
      const response = await fetch(endpoint.path, options);
      const { data, text } = await readResponse(response);
      const elapsed = Math.round(performance.now() - startedAt);
      setStatus({ label: `HTTP ${response.status} · ${elapsed} ms`, state: response.ok ? "success" : "error" });
      if (response.ok) {
        setResponseView({ kind: "success", endpoint, parsed: data, raw: text, requestPayload: payload });
        if (endpoint.id === "documents") {
          onQueueStale();
          onCollectionsStale();
        }
      } else {
        setResponseView({ kind: "error", value: data ?? text, fallbackMessage: `HTTP ${response.status}` });
      }
    } catch (error) {
      setStatus({ label: "Request failed", state: "error" });
      setResponseView({ kind: "error", value: { error: { code: "network_error", message: error.message } } });
    } finally {
      setPending(false);
    }
  };

  return html`
    <section id="api-tab" class="tab-panel api-tab" role="tabpanel" aria-labelledby="api-tab-button" hidden=${!active}>
      <section class="workspace-toolbar endpoint-toolbar">
        <label class="endpoint-selector">
          <select value=${selectedID} disabled=${pending} onChange=${(event) => selectEndpoint(event.currentTarget.value)}>
            ${endpoints.map((endpoint) => html`
              <option value=${endpoint.id} key=${endpoint.id}>${endpoint.label}</option>
            `)}
          </select>
        </label>
        <span class="endpoint-address">
          <strong class=${selectedEndpoint.method.toLowerCase()}>${selectedEndpoint.method}</strong>
          <code>${selectedEndpoint.path}</code>
        </span>
      </section>

      <div class="api-layout">
        <section class="workspace-section request-panel">
          <header class="panel-header"><h2>Request</h2>
            <button class="tertiary-button" type="button" disabled=${pending} onClick=${resetRequest}>Reset</button>
          </header>
          <form id="api-test-form" class="api-test-form" onSubmit=${executeRequest}>
            <section id="request-fields" class="structured-request-fields" aria-label="Request parameters">
              ${selectedEndpoint.body === null
                ? html`<${Placeholder} className="response-placeholder" message="This endpoint has no request body." />`
                : html`<${RequestObjectFields} value=${formValue} endpointID=${selectedID}
                    collectionCatalog=${collectionCatalog} onChange=${updateField} onArrayAction=${mutateArray} />`}
            </section>
            <${RequestPreview} value=${formValue} endpoint=${selectedEndpoint} />
            <div class="form-actions">
              <button class="primary-button" type="submit" disabled=${pending}>${pending ? "Sending…" : "Send request"}</button>
            </div>
          </form>
        </section>

        <section class="workspace-section response-panel" aria-live="polite">
          <header class="panel-header"><h2>Response</h2><${StatusBadge} label=${status.label} state=${status.state} /></header>
          <div id="response-content" class="response-content"><${ApiResponseContent} view=${responseView} /></div>
        </section>
      </div>
    </section>
  `;
}

function RequestPreview({ value, endpoint }) {
  const [open, setOpen] = useState(false);
  const [preview, setPreview] = useState("");

  useEffect(() => {
    if (!open || endpoint.body === null) {
      setPreview("");
      return undefined;
    }
    const timer = window.setTimeout(() => {
      setPreview(JSON.stringify(buildRequestPayload(value, endpoint, false), null, 2));
    }, 150);
    return () => window.clearTimeout(timer);
  }, [open, value, endpoint]);

  if (endpoint.body === null) return null;
  return html`
    <details class="request-preview" onToggle=${(event) => setOpen(event.currentTarget.open)}>
      <summary>Preview request JSON</summary>
      ${open && html`<pre id="request-preview">${preview}</pre>`}
    </details>
  `;
}
