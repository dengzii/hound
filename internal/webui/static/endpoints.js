const standardChunkingDefaults = { size: 800, overlap: 120, parent_size: 2400 };
const chunkingDefaultsByDocumentType = {
  wikipedia: { size: 600, overlap: 80, parent_size: 1800 },
  legal: { size: 800, overlap: 80, parent_size: 2400 },
};

export function chunkingDefaultsForDocumentType(documentType) {
  return chunkingDefaultsByDocumentType[documentType] ?? standardChunkingDefaults;
}

export const endpoints = [
  { id: "health", label: "Health Check", method: "GET", path: "/healthz", body: null },
  { id: "readiness", label: "Readiness Check", method: "GET", path: "/readyz", body: null },
  { id: "metrics", label: "Metrics", method: "GET", path: "/metrics", body: null },
  { id: "collections", label: "List Collections", method: "GET", path: "/api/v1/collections", body: null },
  {
    id: "documents",
    label: "Create Documents",
    method: "POST",
    path: "/api/v1/documents",
    body: {
      document_type: "document",
      collection: "",
      preprocessing: { strategy: "auto" },
      chunking: { ...chunkingDefaultsForDocumentType("document"), max_tokens: "" },
      documents: [{
        id: "doc-001",
        title: "Example document",
        uri: "",
        mime_type: "text/plain",
        content: "Document content",
        source: {
          type: "document",
          uri: "",
          path: "",
          filename: "",
          file_size: "",
          content_sha256: "",
          page: "",
          section: "",
        },
        metadata: {
          content_type: "document",
          chunk_role: "body",
          retrieval_intents: ["reference"],
          language: "en",
          status: "active",
        },
      }],
    },
  },
  {
    id: "query-understanding",
    label: "Query Understanding",
    method: "POST",
    path: "/api/v1/query/understand",
    body: { query: "Compare vector search and keyword search" },
  },
  {
    id: "search",
    label: "Vector Search",
    method: "POST",
    path: "/api/v1/search",
    body: { collection: "", query: "Example query", understand: false, intent: "", instruction: "", top_k: 10, hnsw_ef: "", min_score: "", evidence_limit: 3, filter: {} },
  },
  {
    id: "hybrid-search",
    label: "Hybrid Search",
    method: "POST",
    path: "/api/v1/search/hybrid",
    body: {
      collection: "",
      query: "Example query",
      understand: false,
      intent: "",
      instruction: "",
      top_k: 10,
      hnsw_ef: "",
      min_score: "",
      evidence_limit: 3,
      filter: {},
      vector_weight: 0.7,
      keyword_weight: 0.3,
      rerank: false,
    },
  },
  {
    id: "embeddings",
    label: "Create Embeddings",
    method: "POST",
    path: "/api/v1/embeddings",
    body: { inputs: ["Example text"], purpose: "document", instruction: "", model: "" },
  },
  {
    id: "rerank",
    label: "Rerank Documents",
    method: "POST",
    path: "/api/v1/rerank",
    body: {
      query: "Example query",
      documents: [
        { id: "doc-001", content: "First candidate document", metadata: {} },
        { id: "doc-002", content: "Second candidate document", metadata: {} },
      ],
      top_k: 2,
      model: "",
    },
  },
  {
    id: "web-search",
    label: "Web Search",
    method: "POST",
    path: "/api/v1/web/search",
    body: { query: "Example query", top_k: 10, language: "en", region: "", safe_mode: "" },
  },
  {
    id: "web-fetch",
    label: "Web Fetch",
    method: "POST",
    path: "/api/v1/web/fetch",
    body: { url: "https://example.com", render_javascript: false, extract_main_text: true },
  },
  {
    id: "agentic-search",
    label: "Agentic Search",
    method: "POST",
    path: "/api/v1/agentic/search",
    body: { query: "Example query", instructions: "Find and summarize reliable sources", max_steps: 5 },
  },
  {
    id: "agentic-fetch",
    label: "Agentic Fetch",
    method: "POST",
    path: "/api/v1/agentic/fetch",
    body: { url: "https://example.com", instructions: "Extract the main page content", max_steps: 5 },
  },
];

export function fieldLabel(key) {
  const labels = {
    collection: "Collection", document_type: "Document Type", query: "Query", top_k: "Top K", hnsw_ef: "HNSW EF", min_score: "Minimum Score",
    evidence_limit: "Evidence Limit", filter: "Filter", understand: "Understand Query", intent: "Retrieval Intent", instruction: "Embedding Instruction", vector_weight: "Vector Weight", keyword_weight: "Keyword Weight",
    rerank: "Enable Reranking", inputs: "Inputs", purpose: "Embedding Purpose", model: "Model Override", documents: "Documents",
    id: "ID", title: "Title", content: "Content", input_text: "Input Text", metadata: "Metadata", preprocessing: "Preprocessing", chunking: "Chunking",
    strategy: "Strategy", size: "Chunk Size", overlap: "Chunk Overlap", parent_size: "Parent Size", max_tokens: "Maximum Tokens", uri: "URI",
    mime_type: "MIME Type", source: "Source", type: "Source Type", path: "Source Path", filename: "Filename",
    file_size: "File Size", content_sha256: "Content SHA-256", page: "Page", section: "Section", url: "URL",
    extract_main_text: "Extract Main Text", render_javascript: "Render JavaScript", language: "Language", region: "Region",
    safe_mode: "Safe Mode", instructions: "Instructions", max_steps: "Maximum Steps",
  };
  return labels[key] || key.replaceAll("_", " ");
}

export function fieldHelp(key) {
  const help = {
    collection: "Leave blank to use the server default.",
    document_type: "Routes ingestion to documents, qa, books, wikipedia, or laws and applies the matching profile.",
    filter: 'JSON object, for example {"status":"active"}.',
    metadata: "JSON object; omitted when blank.",
    model: "Leave blank to use the configured model.",
    hnsw_ef: "Leave blank to use the configured Qdrant HNSW search breadth.",
    min_score: "Leave blank to return results at any score.",
    evidence_limit: "Maximum matching child chunks returned per parent.",
    understand: "Merge original-query recall with high-confidence query-understanding subqueries.",
    intent: "Select a controlled retrieval-task instruction; an explicit instruction takes precedence.",
    instruction: "Optional query-side instruction. Search intent templates use Qwen's Instruct/Query format.",
    vector_weight: "Vector contribution to hybrid result fusion.",
    keyword_weight: "Keyword contribution to hybrid result fusion.",
    strategy: "Auto works for most content; select a format to override detection.",
    size: "Prefilled from the selected document profile; clear to use the server default.",
    overlap: "Prefilled from the selected document profile; must be smaller than chunk size.",
    parent_size: "Prefilled from the selected document profile; must be at least the chunk size.",
    max_tokens: "Optional conservative token ceiling applied in addition to the character limit.",
    content_sha256: "Optional 64-character hexadecimal content hash.",
    safe_mode: "Leave blank to use the configured safety level.",
  };
  return help[key];
}

export const optionSets = {
  document_type: [["document", "Document"], ["qa", "Q&A"], ["book", "Book"], ["wikipedia", "Wikipedia"], ["legal", "Legal"]],
  purpose: [["document", "Document"], ["query", "Query"]],
  intent: [
    ["", "No intent"], ["factoid", "Factoid"], ["definition", "Definition"], ["how_to", "How-to"],
    ["troubleshooting", "Troubleshooting"], ["comparison", "Comparison"], ["conceptual", "Conceptual"],
    ["reference", "Reference"], ["navigational", "Navigational"], ["summarization", "Summarization"],
  ],
  strategy: [
    ["auto", "Auto detect"], ["plain", "Plain text / fixed width"], ["text", "Semantic text boundaries"],
    ["markdown", "Markdown sections"], ["pdf", "PDF pages"], ["word", "Word headings and paragraphs"],
    ["xml", "XML elements"], ["json", "JSON values"], ["jsonl", "JSON Lines records"], ["csv", "CSV rows"],
    ["html", "HTML main content"], ["code", "Source declarations"],
    ["wikipedia", "Wikipedia lead and sections"], ["legal", "Legal chapters and articles"],
  ],
  safe_mode: [["", "Server default"], ["off", "Off"], ["moderate", "Moderate"], ["strict", "Strict"]],
};
