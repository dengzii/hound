import { html } from "../ui.js";

export const pages = [
  { id: "api", label: "API" },
  { id: "upload", label: "Upload" },
  { id: "queue", label: "Ingest" },
  { id: "database", label: "Database" },
];

export function AppShell({ activePage, onNavigate, children }) {
  return html`
    <div class="app-shell">
      <header class="app-header">
        <div class="app-header-inner">
          <div class="header-brand" aria-label="Hound admin">
            <span class="brand-mark">R</span>
            <span class="brand-copy"><strong>Hound</strong></span>
          </div>
          <nav class="top-navigation" aria-label="Primary navigation">
            ${pages.map((item) => html`
              <button id=${`${item.id}-tab-button`} class=${`tab-nav-item${activePage === item.id ? " active" : ""}`}
                type="button" aria-current=${activePage === item.id ? "page" : undefined}
                onClick=${() => onNavigate(item.id)} key=${item.id}>
                ${item.label}
              </button>
            `)}
          </nav>
        </div>
      </header>
      <div class="content-scroll">
        <main class=${`page-content page-content-${activePage}`}>${children}</main>
      </div>
    </div>
  `;
}
