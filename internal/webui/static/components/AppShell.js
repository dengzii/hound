import { html } from "../ui.js";

export const pages = [
  { id: "api", label: "API Tester", title: "API Tester", description: "Build requests and inspect live service responses.", icon: "terminal" },
  { id: "upload", label: "Document Upload", title: "Document Upload", description: "Upload source files and configure ingestion.", icon: "upload" },
  { id: "queue", label: "Ingestion Queue", title: "Ingestion Queue", description: "Monitor queued and active ingestion tasks.", icon: "queue" },
  { id: "database", label: "Database", title: "Database", description: "Inspect vector storage health and records.", icon: "database" },
];

function NavigationIcon({ name }) {
  if (name === "upload") {
    return html`<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 16V4m0 0L7.5 8.5M12 4l4.5 4.5M5 14v5h14v-5" /></svg>`;
  }
  if (name === "queue") {
    return html`<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M6 7h12M6 12h12M6 17h8" /><circle cx="4" cy="7" r=".8" /><circle cx="4" cy="12" r=".8" /><circle cx="4" cy="17" r=".8" /></svg>`;
  }
  if (name === "database") {
    return html`<svg viewBox="0 0 24 24" aria-hidden="true"><ellipse cx="12" cy="5.5" rx="7" ry="3" /><path d="M5 5.5v6c0 1.7 3.1 3 7 3s7-1.3 7-3v-6M5 11.5v6c0 1.7 3.1 3 7 3s7-1.3 7-3v-6" /></svg>`;
  }
  return html`<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 6.5h14v11H5zM8 10l2 2-2 2m4 0h4" /></svg>`;
}

export function AppShell({ activePage, health, onNavigate, children }) {
  const page = pages.find((item) => item.id === activePage) ?? pages[0];
  return html`
    <div class="app-shell">
      <aside class="app-sidebar">
        <div class="sidebar-brand" aria-label="Hound admin">
          <span class="brand-mark">R</span>
          <span class="brand-copy"><strong>Hound</strong><small>Admin</small></span>
        </div>
        <nav class="sidebar-navigation" aria-label="Primary navigation">
          ${pages.map((item) => html`
            <button id=${`${item.id}-tab-button`} class=${`nav-item${activePage === item.id ? " active" : ""}`}
              type="button" aria-current=${activePage === item.id ? "page" : undefined}
              onClick=${() => onNavigate(item.id)} key=${item.id} title=${item.label}>
              <span class="nav-icon"><${NavigationIcon} name=${item.icon} /></span>
              <span class="nav-label">${item.label}</span>
            </button>
          `)}
        </nav>
        <div class="sidebar-footer"><span>v1 API</span></div>
      </aside>

      <section class="app-workspace">
        <header class="app-header">
          <div class="page-heading"><h1>${page.title}</h1><p>${page.description}</p></div>
          <div class=${`service-status ${health.state}`} aria-live="polite">
            <span class=${`health-dot ${health.state}`}></span>
            <span>${health.label}</span>
          </div>
        </header>
        <div class="content-scroll">
          <main class=${`page-content page-content-${activePage}`}>${children}</main>
        </div>
      </section>
    </div>
  `;
}
