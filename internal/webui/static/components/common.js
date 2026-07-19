import { html, useMemo, useState } from "../ui.js";

function rawText(value) {
  if (typeof value === "string") return value;
  return JSON.stringify(value, null, 2) ?? "";
}

export function StatusBadge({ label, state = "neutral" }) {
  return html`<span class=${`status-badge ${state}`}>${label}</span>`;
}

export function collectionLabel(value) {
  const name = String(value || "").trim();
  if (!name) return "Default collection";
  if (name.toLowerCase() === "qa") return "Q&A";
  return name.split(/[-_\s]+/).filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1)).join(" ");
}

export function CollectionSelect({ catalog, value = "", disabled = false, dataPath, id, onChange }) {
  const collections = Array.isArray(catalog?.collections) ? catalog.collections : [];
  const selected = String(value || "");
  const options = collections.includes(selected) || !selected
    ? collections
    : [selected, ...collections].sort((left, right) => left.localeCompare(right));
  const defaultName = String(catalog?.defaultCollection || "").trim();
  const defaultLabel = defaultName ? `Default · ${collectionLabel(defaultName)}` : "Server default";
  return html`
    <select id=${id} value=${selected} disabled=${disabled || catalog?.loading} data-path=${dataPath}
      onChange=${(event) => onChange(event.currentTarget.value)}>
      <option value="">${catalog?.loading ? "Loading collections…" : defaultLabel}</option>
      ${options.map((name) => html`<option value=${name} key=${name}>${collectionLabel(name)}</option>`)}
    </select>
  `;
}

export function Placeholder({ className, message, pending = false }) {
  return html`<div class=${`${className}${pending ? " pending" : ""}`}>${message}</div>`;
}

export function RawResponse({ value, compact = false }) {
  const text = useMemo(() => rawText(value), [value]);
  return html`<pre class=${`raw-response${compact ? " compact" : ""}`}>${text}</pre>`;
}

export function RawResponseDetails({ value, label = "View raw response" }) {
  const [open, setOpen] = useState(false);
  return html`
    <details class="raw-response-details" onToggle=${(event) => setOpen(event.currentTarget.open)}>
      <summary>${label}</summary>
      ${open && html`<${RawResponse} value=${value} compact=${true} />`}
    </details>
  `;
}

export function ErrorResponse({ value, fallbackMessage = "Request failed" }) {
  const errorValue = value && typeof value === "object" ? value.error : undefined;
  const code = errorValue?.code || "request_failed";
  const message = errorValue?.message || (typeof value === "string" && value) || fallbackMessage;
  return html`
    <div class="response-error-card">
      <div class="response-error-heading">
        <strong>Request failed</strong>
        <code>${code}</code>
      </div>
      <p>${message}</p>
      ${value && typeof value === "object" && html`<${RawResponseDetails} value=${value} />`}
    </div>
  `;
}

export function ResponseStat({ label, value }) {
  return html`<div class="response-stat"><span>${label}</span><strong>${value}</strong></div>`;
}
