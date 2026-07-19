import { html, useCallback, useEffect, useMemo, useRef, useState } from "../ui.js";
import { formatDateTime, nonNegativeInteger, numberFormatter } from "../utils.js";

const queueRefreshInterval = 5000;
const queueTaskLimit = 100;
const queueHistoryLimit = 500;

function queueTaskCounts(tasks) {
  return tasks.reduce((counts, task) => {
    if (Object.hasOwn(counts, task.status)) counts[task.status] += 1;
    return counts;
  }, { queued: 0, running: 0, completed: 0, failed: 0 });
}

function normalizeQueueStatus(value, tasks) {
  const counts = queueTaskCounts(tasks);
  const source = value && typeof value === "object" ? value : {};
  const queued = nonNegativeInteger(source.queued, counts.queued);
  const running = nonNegativeInteger(source.running, counts.running);
  let state = source.state;
  if (!["idle", "waiting", "processing", "closed"].includes(state)) {
    state = running > 0 ? "processing" : queued > 0 ? "waiting" : "idle";
  }
  return {
    state,
    capacity: nonNegativeInteger(source.capacity, undefined),
    workers: nonNegativeInteger(source.workers, undefined),
    queued,
    running,
    completed: nonNegativeInteger(source.completed, counts.completed),
    failed: nonNegativeInteger(source.failed, counts.failed),
  };
}

function queueStatePresentation(state) {
  switch (state) {
    case "processing": return { label: "Processing", className: "processing" };
    case "waiting": return { label: "Waiting", className: "waiting" };
    case "closed": return { label: "Closed", className: "closed" };
    default: return { label: "Idle", className: "idle" };
  }
}

function ingestionTaskPresentation(status) {
  switch (status) {
    case "running": return { label: "Running" };
    case "completed": return { label: "Completed" };
    case "failed": return { label: "Failed" };
    default: return { label: "Queued" };
  }
}

function queueTaskTitle(task) {
  const titles = Array.isArray(task.document_titles) ? task.document_titles.filter(Boolean) : [];
  if (!titles.length) return task.document_count === 1 ? "Untitled document" : `${task.document_count ?? 0} documents`;
  return titles.length === 1 ? titles[0] : `${titles[0]} and ${titles.length - 1} more`;
}

function queueTaskSummary(task) {
  switch (task.status) {
    case "running": return "Preprocessing, chunking, summarizing, embedding, and writing vectors.";
    case "completed": return `Created ${numberFormatter.format(task.created_chunks ?? 0)} child chunks and ${numberFormatter.format(task.created_summaries ?? 0)} summaries.`;
    case "failed": return "Processing stopped. Remaining documents will not continue.";
    default: return "Accepted and waiting for an ingestion worker.";
  }
}

function QueueTaskStat({ label, value }) {
  return html`<div class="queue-task-stat"><span>${label}</span><strong>${numberFormatter.format(value ?? 0)}</strong></div>`;
}

function QueueTaskCard({ task }) {
  const status = ["queued", "running", "completed", "failed"].includes(task.status) ? task.status : "queued";
  const presentation = ingestionTaskPresentation(status);
  const documentCount = nonNegativeInteger(task.document_count, 0);
  const processedDocuments = nonNegativeInteger(task.processed_documents, 0);
  const progress = documentCount ? Math.min(100, Math.round((processedDocuments / documentCount) * 100)) : 0;
  const titles = Array.isArray(task.document_titles) ? task.document_titles.filter(Boolean) : [];
  return html`
    <article class=${`queue-task-card ${status}`}>
      <div class="queue-task-heading">
        <div class="queue-task-identity">
          <div class="queue-task-title-line">
            <span class=${`queue-task-status ${status}`}>${presentation.label}</span><strong>${queueTaskTitle(task)}</strong>
          </div>
          <code>${task.id || "—"}</code><p>${queueTaskSummary(task)}</p>
        </div>
        <div class="queue-task-collection"><span>Collection</span><strong>${task.collection || "—"}</strong></div>
      </div>
      <div class="queue-task-progress">
        <div class="queue-task-progress-heading">
          <span>Document progress</span><strong>${numberFormatter.format(processedDocuments)} / ${numberFormatter.format(documentCount)}</strong>
        </div>
        <div class="queue-task-progress-track"><span class=${status} style=${`width: ${progress}%`}></span></div>
      </div>
      <div class="queue-task-stats">
        <${QueueTaskStat} label="Processed" value=${processedDocuments} />
        <${QueueTaskStat} label="Summaries" value=${task.created_summaries} />
        <${QueueTaskStat} label="Parent Chunks" value=${task.created_parents} />
        <${QueueTaskStat} label="Child Chunks" value=${task.created_chunks} />
      </div>
      <div class="queue-task-timeline">
        <span>Created ${formatDateTime(task.created_at)}</span><span>Started ${formatDateTime(task.started_at)}</span>
        <span>Finished ${formatDateTime(task.finished_at)}</span>
      </div>
      ${titles.length > 1 && html`
        <div class="queue-task-documents">${titles.map((title, index) => html`<span key=${`${title}-${index}`}>${title}</span>`)}</div>
      `}
      ${task.error && html`<div class="queue-task-error">${task.error}</div>`}
    </article>
  `;
}

function QueueOverview({ status }) {
  if (!status) {
    return html`
      <div class="queue-overview">
        <div class="queue-state-card"><span class="queue-state-dot"></span><div><span>Queue status</span><strong>Checking</strong><small>— workers · capacity —</small></div></div>
        <div class="queue-metrics"><div><span>Queued</span><strong>0</strong></div><div><span>Running</span><strong>0</strong></div><div><span>Completed</span><strong>0</strong></div><div><span>Failed</span><strong>0</strong></div></div>
      </div>
    `;
  }
  const presentation = queueStatePresentation(status.state);
  return html`
    <div class="queue-overview">
      <div class="queue-state-card">
        <span class=${`queue-state-dot ${presentation.className}`}></span>
        <div><span>Queue status</span><strong>${presentation.label}</strong>
          <small>${status.workers === undefined ? "—" : numberFormatter.format(status.workers)} workers · capacity ${status.capacity === undefined ? "—" : numberFormatter.format(status.capacity)}</small></div>
      </div>
      <div class="queue-metrics">
        <div><span>Queued</span><strong>${numberFormatter.format(status.queued)}</strong></div>
        <div><span>Running</span><strong>${numberFormatter.format(status.running)}</strong></div>
        <div><span>Completed</span><strong>${numberFormatter.format(status.completed)}</strong></div>
        <div><span>Failed</span><strong>${numberFormatter.format(status.failed)}</strong></div>
      </div>
    </div>
  `;
}

export function IngestionQueue({ active, revision }) {
  const loadingRef = useRef(false);
  const loadedRef = useRef(false);
  const seenRevision = useRef(revision);
  const [tasks, setTasks] = useState([]);
  const [total, setTotal] = useState(0);
  const [status, setStatus] = useState(null);
  const [filter, setFilter] = useState("");
  const [taskLimit, setTaskLimit] = useState(queueTaskLimit);
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [loaded, setLoaded] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [lastUpdated, setLastUpdated] = useState({ text: "Not refreshed", className: "" });

  const refresh = useCallback(async () => {
    if (loadingRef.current) return;
    loadingRef.current = true;
    setLoading(true);
    setError("");
    try {
      const response = await fetch(`/api/v1/tasks?limit=${taskLimit}`);
      const data = await response.json();
      if (!response.ok) throw new Error(data?.error?.message || `HTTP ${response.status}`);
      const nextTasks = Array.isArray(data.tasks) ? data.tasks : [];
      setTasks(nextTasks);
      setTotal(nonNegativeInteger(data.total, nextTasks.length));
      setStatus(normalizeQueueStatus(data.queue, nextTasks));
      loadedRef.current = true;
      setLoaded(true);
      setLastUpdated({ text: `Updated ${new Date().toLocaleTimeString("en-US", { hour12: false })}`, className: "" });
    } catch (refreshError) {
      setLastUpdated({ text: "Refresh failed", className: "error" });
      if (!loadedRef.current) setError(refreshError.message);
    } finally {
      loadingRef.current = false;
      setLoading(false);
    }
  }, [taskLimit]);

  useEffect(() => {
    if (!active) return undefined;
    const poll = () => {
      if (!document.hidden) refresh();
    };
    poll();
    if (!autoRefresh) return undefined;
    const handleVisibilityChange = () => {
      if (!document.hidden) refresh();
    };
    document.addEventListener("visibilitychange", handleVisibilityChange);
    const timer = window.setInterval(poll, queueRefreshInterval);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", handleVisibilityChange);
    };
  }, [active, autoRefresh, refresh]);

  useEffect(() => {
    if (revision === seenRevision.current) return;
    seenRevision.current = revision;
    loadedRef.current = false;
    setLoaded(false);
    setLastUpdated({ text: "New task detected", className: "stale" });
    if (active) refresh();
  }, [active, refresh, revision]);

  const filteredTasks = useMemo(() => filter ? tasks.filter((task) => task.status === filter) : tasks, [filter, tasks]);
  const loadHistory = () => {
    setAutoRefresh(false);
    setTaskLimit(queueHistoryLimit);
  };
  const setAutoRefreshEnabled = (enabled) => {
    setAutoRefresh(enabled);
    if (enabled) setTaskLimit(queueTaskLimit);
  };
  const totalLabel = total > tasks.length && !filter
    ? `${numberFormatter.format(tasks.length)} of ${numberFormatter.format(total)} tasks`
    : `${numberFormatter.format(filteredTasks.length)} ${filteredTasks.length === 1 ? "task" : "tasks"}`;

  let content;
  if (loading && !loaded) content = html`<div class="queue-placeholder pending">Loading ingestion tasks…</div>`;
  else if (error && !loaded) {
    content = html`<div class="queue-error"><strong>Could not load the queue</strong><span>${error}</span></div>`;
  } else if (!filteredTasks.length) {
    content = html`<div class="queue-placeholder">${filter ? "No tasks match this status." : "No ingestion tasks yet."}</div>`;
  } else content = filteredTasks.map((task) => html`<${QueueTaskCard} task=${task} key=${task.id} />`);

  return html`
    <section id="queue-tab" class="tab-panel" role="tabpanel" aria-labelledby="queue-tab-button" hidden=${!active}>
      <section class="workspace-section queue-panel">
        <header class="panel-header">
          <div class="queue-heading"><h2>Tasks</h2><span class=${lastUpdated.className}>${lastUpdated.text}</span></div>
          <button class="secondary-button" type="button" disabled=${loading} onClick=${refresh}>${loading ? "Refreshing…" : "Refresh"}</button>
        </header>
        <div class="queue-content">
          <${QueueOverview} status=${status} />
          <div class="queue-toolbar">
            <label><span>Status</span>
              <select value=${filter} onChange=${(event) => setFilter(event.currentTarget.value)}>
                <option value="">All tasks</option><option value="queued">Queued</option><option value="running">Running</option>
                <option value="completed">Completed</option><option value="failed">Failed</option>
              </select></label>
            <label class="queue-auto-refresh"><input type="checkbox" checked=${autoRefresh}
              onChange=${(event) => setAutoRefreshEnabled(event.currentTarget.checked)} /><span>Refresh every 5 seconds</span></label>
            ${total > tasks.length && taskLimit < queueHistoryLimit && html`
              <button class="tertiary-button queue-history-button" type="button" disabled=${loading} onClick=${loadHistory}>Load older tasks</button>
            `}
            <span class="queue-result-count">${totalLabel}</span>
          </div>
          <div id="queue-task-content" class="queue-task-content" aria-live="polite">${content}</div>
        </div>
      </section>
    </section>
  `;
}
