import { html, useCallback, useEffect, useState } from "../ui.js";
import { ApiTester } from "./ApiTester.js";
import { AppShell, pages } from "./AppShell.js";
import { DatabaseManager } from "./DatabaseManager.js";
import { DocumentUpload } from "./DocumentUpload.js";
import { IngestionQueue } from "./IngestionQueue.js";

function tabFromLocation() {
  const value = window.location.hash.slice(1);
  return pages.some((page) => page.id === value) ? value : "api";
}

export function App() {
  const [activeTab, setActiveTab] = useState(tabFromLocation);
  const [health, setHealth] = useState({ label: "Checking service", state: "" });
  const [queueRevision, setQueueRevision] = useState(0);
  const [collectionCatalog, setCollectionCatalog] = useState({
    collections: [], defaultCollection: "", loading: true, error: "",
  });

  const refreshCollections = useCallback(async () => {
    setCollectionCatalog((current) => ({ ...current, loading: true, error: "" }));
    try {
      const response = await fetch("/api/v1/collections");
      const data = await response.json();
      if (!response.ok) throw new Error(data?.error?.message || `HTTP ${response.status}`);
      const collections = Array.isArray(data.collections)
        ? data.collections.filter((value) => typeof value === "string" && value.trim())
        : [];
      setCollectionCatalog({
        collections,
        defaultCollection: typeof data.default_collection === "string" ? data.default_collection : "",
        loading: false,
        error: "",
      });
    } catch (error) {
      setCollectionCatalog((current) => ({ ...current, loading: false, error: error.message }));
    }
  }, []);

  useEffect(() => {
    let cancelled = false;
    fetch("/readyz")
      .then((response) => {
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        if (!cancelled) setHealth({ label: "Service online", state: "online" });
      })
      .catch(() => {
        if (!cancelled) setHealth({ label: "Service unavailable", state: "offline" });
      });
    return () => { cancelled = true; };
  }, []);

  useEffect(() => {
    refreshCollections();
  }, [refreshCollections]);

  useEffect(() => {
    const handleHashChange = () => setActiveTab(tabFromLocation());
    window.addEventListener("hashchange", handleHashChange);
    window.addEventListener("popstate", handleHashChange);
    return () => {
      window.removeEventListener("hashchange", handleHashChange);
      window.removeEventListener("popstate", handleHashChange);
    };
  }, []);

  const activateTab = (tabName) => {
    if (tabName === activeTab) return;
    setActiveTab(tabName);
    history.pushState(null, "", `#${tabName}`);
  };

  const markQueueStale = () => setQueueRevision((value) => value + 1);

  return html`
    <${AppShell} activePage=${activeTab} health=${health} onNavigate=${activateTab}>
      <${ApiTester} active=${activeTab === "api"} collectionCatalog=${collectionCatalog}
        onQueueStale=${markQueueStale} onCollectionsStale=${refreshCollections} />
      <${DocumentUpload} active=${activeTab === "upload"} collectionCatalog=${collectionCatalog}
        onQueueStale=${markQueueStale} onCollectionsStale=${refreshCollections} />
      <${IngestionQueue} active=${activeTab === "queue"} revision=${queueRevision} />
      <${DatabaseManager} active=${activeTab === "database"} collectionCatalog=${collectionCatalog}
        onCollectionsRefresh=${refreshCollections} />
    </${AppShell}>
  `;
}
