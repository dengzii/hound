import { html, useRef, useState } from "../ui.js";
import { FormError, formatByteSize, formatDateTime, numberFormatter, readResponse } from "../utils.js";
import { CollectionSelect, ErrorResponse, Placeholder, RawResponse, RawResponseDetails, StatusBadge } from "./common.js";

const maxUploadFiles = 100;
const initialSettings = {
  collection: "",
  documentType: "",
  strategy: "auto",
  chunkSize: "",
  chunkOverlap: "",
  parentSize: "",
  maxTokens: "",
  sourceType: "upload",
  sourceURI: "",
  sourcePath: "",
  page: "",
  section: "",
  metadata: "",
};

function uploadFileKey(file) {
  return `${file.name}\u0000${file.size}\u0000${file.lastModified}`;
}

function readOptionalInteger(rawValue, label, minimum, field) {
  const text = rawValue.trim();
  if (!text) return undefined;
  const value = Number(text);
  if (!Number.isInteger(value) || value < minimum) {
    throw new FormError(`${label} must be an integer of at least ${minimum}.`, field);
  }
  return value;
}

function parseMetadata(rawValue) {
  const text = rawValue.trim();
  if (!text) return undefined;
  try {
    const value = JSON.parse(text);
    if (!value || Array.isArray(value) || typeof value !== "object") throw new Error("must be a JSON object");
    return value;
  } catch (error) {
    throw new FormError(`Shared metadata is invalid: ${error.message}`, "upload-metadata");
  }
}

function buildUploadFormData(files, settings) {
  if (!files.length) throw new FormError("Select at least one file to upload.", "upload-files");
  if (files.length > maxUploadFiles) throw new FormError(`A single upload supports up to ${maxUploadFiles} files.`, "upload-files");
  const emptyFile = files.find((file) => file.size === 0);
  if (emptyFile) throw new FormError(`“${emptyFile.name}” is empty.`, "upload-files");

  const chunkSize = readOptionalInteger(settings.chunkSize, "Chunk size", 1, "upload-chunk-size");
  const chunkOverlap = readOptionalInteger(settings.chunkOverlap, "Chunk overlap", 0, "upload-chunk-overlap");
  const parentSize = readOptionalInteger(settings.parentSize, "Parent size", 1, "upload-parent-size");
  const maxTokens = readOptionalInteger(settings.maxTokens, "Maximum tokens", 1, "upload-max-tokens");
  if (chunkSize !== undefined && chunkOverlap !== undefined && chunkOverlap >= chunkSize) {
    throw new FormError("Chunk overlap must be smaller than chunk size.", "upload-chunk-overlap");
  }
  if (chunkSize !== undefined && parentSize !== undefined && parentSize < chunkSize) {
    throw new FormError("Parent size must be at least the chunk size.", "upload-parent-size");
  }

  const metadata = parseMetadata(settings.metadata);
  const formData = new FormData();
  files.forEach((file) => formData.append("files", file, file.name));
  if (settings.collection.trim()) formData.append("collection", settings.collection.trim());
  if (settings.documentType.trim()) formData.append("document_type", settings.documentType.trim());
  if (settings.strategy.trim()) formData.append("strategy", settings.strategy.trim());
  if (chunkSize !== undefined) formData.append("size", String(chunkSize));
  if (chunkOverlap !== undefined) formData.append("overlap", String(chunkOverlap));
  if (parentSize !== undefined) formData.append("parent_size", String(parentSize));
  if (maxTokens !== undefined) formData.append("max_tokens", String(maxTokens));
  if (settings.sourceType.trim()) formData.append("source_type", settings.sourceType.trim());
  if (settings.sourceURI.trim()) formData.append("source_uri", settings.sourceURI.trim());
  if (settings.sourcePath.trim()) formData.append("source_path", settings.sourcePath.trim());
  const page = readOptionalInteger(settings.page, "Page", 1, "upload-page");
  if (page !== undefined) formData.append("page", String(page));
  if (settings.section.trim()) formData.append("section", settings.section.trim());
  if (metadata !== undefined) formData.append("metadata", JSON.stringify(metadata));
  return formData;
}

function ingestionTaskPresentation(status) {
  switch (status) {
    case "running": return { label: "Processing", title: "Ingestion in progress" };
    case "completed": return { label: "Completed", title: "Ingestion completed" };
    case "failed": return { label: "Failed", title: "Ingestion failed" };
    default: return { label: "Queued", title: "Task queued" };
  }
}

function UploadTaskDetail({ label, value, code = false }) {
  return html`<div><dt>${label}</dt><dd>${code ? html`<code>${value}</code>` : value}</dd></div>`;
}

function UploadTask({ data }) {
  const task = data?.task;
  if (!task || typeof task !== "object") return html`<${RawResponse} value=${data ?? "No response body"} />`;
  const presentation = ingestionTaskPresentation(task.status);
  const documentTitles = Array.isArray(task.document_titles) ? task.document_titles : [];
  return html`
    <div class="upload-task-view">
      <div class="upload-task-hero">
        <span class=${`upload-task-mark ${task.status || "queued"}`}>✓</span>
        <div class="upload-task-hero-text">
          <strong>${presentation.title}</strong>
          <span>${presentation.label} · Processing continues in the background.</span>
        </div>
      </div>
      <dl class="upload-task-grid">
        <${UploadTaskDetail} label="Task ID" value=${task.id || "—"} code=${true} />
        <${UploadTaskDetail} label="Collection" value=${task.collection || "—"} />
        <${UploadTaskDetail} label="Documents" value=${numberFormatter.format(task.document_count ?? 0)} />
        <${UploadTaskDetail} label="Created" value=${formatDateTime(task.created_at)} />
      </dl>
      ${documentTitles.length > 0 && html`
        <section class="upload-task-documents">
          <div class="upload-task-documents-heading"><strong>Accepted documents</strong><span>${documentTitles.length}</span></div>
          <div class="upload-task-document-list">
            ${documentTitles.map((title, index) => html`<span key=${`${title}-${index}`}>${title}</span>`)}
          </div>
        </section>
      `}
      ${task.error && html`<div class="upload-task-error">${task.error}</div>`}
      <${RawResponseDetails} value=${data} />
    </div>
  `;
}

function UploadResult({ view }) {
  if (view.kind === "placeholder") {
    return html`<${Placeholder} className="upload-result-placeholder" message=${view.message} pending=${view.pending} />`;
  }
  if (view.kind === "error") return html`<${ErrorResponse} value=${view.value} fallbackMessage=${view.fallbackMessage} />`;
  return html`<${UploadTask} data=${view.data} />`;
}

export function DocumentUpload({ active, collectionCatalog, onQueueStale, onCollectionsStale }) {
  const fileInput = useRef(null);
  const [files, setFiles] = useState([]);
  const [settings, setSettings] = useState(initialSettings);
  const [dragging, setDragging] = useState(false);
  const [pending, setPending] = useState(false);
  const [status, setStatus] = useState({ label: "Not uploaded", state: "neutral" });
  const [resultView, setResultView] = useState({ kind: "placeholder", message: "Task details appear here after upload." });

  const totalBytes = files.reduce((total, file) => total + file.size, 0);
  const updateSetting = (key, value) => setSettings((current) => {
    if (key === "collection" && value) return { ...current, collection: value, documentType: "" };
    if (key === "documentType" && value) return { ...current, documentType: value, collection: "" };
    return { ...current, [key]: value };
  });
  const addFiles = (newFiles) => {
    setFiles((current) => {
      const keys = new Set(current.map(uploadFileKey));
      const next = [...current];
      newFiles.forEach((file) => {
        const key = uploadFileKey(file);
        if (!keys.has(key)) {
          next.push(file);
          keys.add(key);
        }
      });
      return next;
    });
  };

  const executeUpload = async (event) => {
    event.preventDefault();
    let formData;
    try {
      formData = buildUploadFormData(files, settings);
    } catch (error) {
      setStatus({ label: "Invalid upload", state: "error" });
      setResultView({ kind: "error", value: { error: { code: "invalid_request", message: error.message } }, fallbackMessage: "Upload settings are invalid." });
      if (error.field === "upload-files") fileInput.current?.focus();
      else document.getElementById(error.field)?.focus();
      return;
    }

    setPending(true);
    setStatus({ label: "Uploading", state: "pending" });
    setResultView({ kind: "placeholder", message: "Uploading files and creating an ingestion task…", pending: true });
    const startedAt = performance.now();
    try {
      const response = await fetch("/api/v1/documents/upload", { method: "POST", body: formData });
      const { data, text } = await readResponse(response);
      const elapsed = Math.round(performance.now() - startedAt);
      setStatus({ label: `HTTP ${response.status} · ${elapsed} ms`, state: response.ok ? "success" : "error" });
      if (response.ok) {
        setResultView({ kind: "success", data: data ?? text });
        setFiles([]);
        onQueueStale();
        onCollectionsStale();
      } else {
        setResultView({ kind: "error", value: data ?? text, fallbackMessage: `HTTP ${response.status}` });
      }
    } catch (error) {
      setStatus({ label: "Upload failed", state: "error" });
      setResultView({ kind: "error", value: { error: { code: "network_error", message: error.message } }, fallbackMessage: "Upload request failed." });
    } finally {
      setPending(false);
    }
  };

  return html`
    <section id="upload-tab" class="tab-panel" role="tabpanel" aria-labelledby="upload-tab-button" hidden=${!active}>
      <div class="upload-layout">
        <section class="workspace-section upload-panel">
          <header class="panel-header">
            <h2>Upload files</h2>
            <span class="upload-endpoint"><strong>POST</strong><code>/api/v1/documents/upload</code></span>
          </header>
          <form id="document-upload-form" class="upload-form" onSubmit=${executeUpload}>
            <label id="upload-dropzone" class=${`upload-dropzone${dragging ? " dragging" : ""}${pending ? " disabled" : ""}`}
              for="upload-files"
              onDragEnter=${(event) => { event.preventDefault(); if (!pending) setDragging(true); }}
              onDragOver=${(event) => { event.preventDefault(); if (!pending && event.dataTransfer) event.dataTransfer.dropEffect = "copy"; }}
              onDragLeave=${(event) => { if (!event.currentTarget.contains(event.relatedTarget)) setDragging(false); }}
              onDrop=${(event) => { event.preventDefault(); setDragging(false); if (!pending) addFiles([...event.dataTransfer.files]); }}>
              <input ref=${fileInput} id="upload-files" class="upload-file-input" type="file" multiple disabled=${pending}
                onChange=${(event) => { addFiles([...event.currentTarget.files]); event.currentTarget.value = ""; }} />
              <span class="upload-dropzone-mark" aria-hidden="true">＋</span>
              <strong>Choose files or drag them here</strong>
              <span>UTF-8 text, Markdown, PDF, DOCX, DOCM, and XML · up to 100 files</span>
            </label>

            <section class="upload-selection" aria-label="Files to upload">
              <div class="upload-selection-heading">
                <div>
                  <strong id="upload-file-summary">${files.length ? `${files.length} ${files.length === 1 ? "file" : "files"} · ${formatByteSize(totalBytes)}` : "No files selected"}</strong>
                  <span>Original filenames become document titles. Files are stored in the configured upload directory.</span>
                </div>
                <button class="tertiary-button" type="button" disabled=${pending || files.length === 0} onClick=${() => setFiles([])}>Clear</button>
              </div>
              <div id="upload-file-list" class="upload-file-list">
                ${files.length === 0
                  ? html`<div class="upload-file-placeholder">Selected files appear here.</div>`
                  : files.map((file, index) => html`
                    <div class="upload-file-item" key=${uploadFileKey(file)}>
                      <div class="upload-file-identity">
                        <strong>${file.name}</strong><span>${file.type || "Unknown type"} · ${formatByteSize(file.size)}</span>
                      </div>
                      <button class="remove-item-button" type="button" disabled=${pending}
                        onClick=${() => setFiles((current) => current.filter((_, fileIndex) => fileIndex !== index))}>Remove</button>
                    </div>
                  `)}
              </div>
            </section>

            <section class="upload-settings" aria-label="Ingestion settings">
              <div class="upload-settings-grid">
                <label><span>Document type <em>Optional</em></span>
                  <select disabled=${pending} value=${settings.documentType} onChange=${(event) => updateSetting("documentType", event.currentTarget.value)}>
                    <option value="">Use collection/default strategy</option><option value="document">Document</option>
                    <option value="qa">Q&A</option><option value="book">Book</option><option value="wikipedia">Wikipedia</option><option value="legal">Legal</option>
                  </select>
                  <small>Routes to a dedicated collection and applies the type profile.</small></label>
                <label><span>Collection <em>Optional</em></span>
                  <${CollectionSelect} catalog=${collectionCatalog} value=${settings.collection} disabled=${pending}
                    onChange=${(value) => updateSetting("collection", value)} /></label>
                <label><span>Preprocessing strategy</span>
                  <select disabled=${pending} value=${settings.strategy} onChange=${(event) => updateSetting("strategy", event.currentTarget.value)}>
                    <option value="auto">Auto detect</option><option value="plain">Plain text / fixed width</option>
                    <option value="text">Semantic text boundaries</option><option value="markdown">Markdown sections</option>
                    <option value="pdf">PDF pages</option><option value="word">Word headings and paragraphs</option><option value="xml">XML elements</option>
                    <option value="json">JSON values</option><option value="jsonl">JSON Lines records</option><option value="csv">CSV rows</option>
                    <option value="html">HTML main content</option><option value="code">Source declarations</option>
                    <option value="wikipedia">Wikipedia lead and sections</option><option value="legal">Legal chapters and articles</option>
                  </select></label>
                <label><span>Chunk size <em>Optional</em></span>
                  <input id="upload-chunk-size" type="number" min="1" step="1" inputMode="numeric" placeholder="Use default"
                    disabled=${pending} value=${settings.chunkSize} onInput=${(event) => updateSetting("chunkSize", event.currentTarget.value)} />
                  <small>Maximum Unicode characters per child chunk. Wikipedia defaults to 600.</small></label>
                <label><span>Chunk overlap <em>Optional</em></span>
                  <input id="upload-chunk-overlap" type="number" min="0" step="1" inputMode="numeric" placeholder="Use default"
                    disabled=${pending} value=${settings.chunkOverlap} onInput=${(event) => updateSetting("chunkOverlap", event.currentTarget.value)} />
                  <small>Must be smaller than chunk size. Wikipedia defaults to 80.</small></label>
                <label><span>Parent size <em>Optional</em></span>
                  <input id="upload-parent-size" type="number" min="1" step="1" inputMode="numeric" placeholder="Use default"
                    disabled=${pending} value=${settings.parentSize} onInput=${(event) => updateSetting("parentSize", event.currentTarget.value)} />
                  <small>Must be at least the chunk size. Wikipedia defaults to 1800.</small></label>
                <label><span>Maximum tokens <em>Optional</em></span>
                  <input id="upload-max-tokens" type="number" min="1" step="1" inputMode="numeric" placeholder="Use character limit"
                    disabled=${pending} value=${settings.maxTokens} onInput=${(event) => updateSetting("maxTokens", event.currentTarget.value)} />
                  <small>Conservative token estimate applied in addition to the character limit.</small></label>
                <label><span>Source type</span><input type="text" autocomplete="off" placeholder="For example: upload, git, web"
                  disabled=${pending} value=${settings.sourceType} onInput=${(event) => updateSetting("sourceType", event.currentTarget.value)} /></label>
                <label class="upload-span-2"><span>Source URI <em>Optional</em></span><input type="text" autocomplete="off" placeholder="For example: https://example.com/repository"
                  disabled=${pending} value=${settings.sourceURI} onInput=${(event) => updateSetting("sourceURI", event.currentTarget.value)} /></label>
                <label class="upload-span-2"><span>Source path <em>Optional</em></span><input type="text" autocomplete="off" placeholder="For example: docs/guide.md"
                  disabled=${pending} value=${settings.sourcePath} onInput=${(event) => updateSetting("sourcePath", event.currentTarget.value)} />
                  <small>Applied to every file in this upload. Leave blank to use each filename.</small></label>
                <label><span>Page <em>Optional</em></span><input id="upload-page" type="number" min="1" step="1" inputMode="numeric" placeholder="For example: 3"
                  disabled=${pending} value=${settings.page} onInput=${(event) => updateSetting("page", event.currentTarget.value)} /></label>
              <label><span>Section <em>Optional</em></span><input type="text" autocomplete="off" placeholder="For example: Architecture / Overview"
                disabled=${pending} value=${settings.section} onInput=${(event) => updateSetting("section", event.currentTarget.value)} /></label>
                <label class="upload-span-2"><span>Shared metadata JSON <em>Optional</em></span>
                  <textarea id="upload-metadata" rows="3" spellcheck="false"
                    placeholder='For example: {"content_type":"book","retrieval_intents":["conceptual"],"language":"en"}'
                    disabled=${pending} value=${settings.metadata} onInput=${(event) => updateSetting("metadata", event.currentTarget.value)}></textarea>
                  <small>Provide one JSON object to apply to every document in this upload.</small></label>
              </div>
            </section>
            <div class="form-actions"><button class="primary-button" type="submit" disabled=${pending}>${pending ? "Uploading…" : "Upload and ingest"}</button></div>
          </form>
        </section>

        <section class="workspace-section upload-result-panel" aria-live="polite">
          <header class="panel-header"><h2>Task</h2><${StatusBadge} label=${status.label} state=${status.state} /></header>
          <div id="upload-result-content" class="upload-result-content"><${UploadResult} view=${resultView} /></div>
        </section>
      </div>
    </section>
  `;
}
