# Hound

Hound 是一个面向文档语料的检索服务，提供异步入库、向量检索、混合检索、
可选重排和内嵌管理界面。服务使用 OpenAI-compatible Embedding 接口，支持
Chromem、Qdrant 和 MongoDB 向量存储。

## 核心能力

- JSON 与文件入库，任务状态可追踪
- 向量检索与基于 Bleve 的混合检索
- parent-child 分块，结果返回完整 parent 及命中 evidence
- `document`、`qa`、`book`、`wikipedia`、`legal` 文档 profile
- 可选查询理解、重排、Embedding 缓存和 Prometheus 指标

## 快速开始

要求 Go 1.26.1+ 和 OpenAI-compatible Embedding 服务。默认配置连接
`http://127.0.0.1:11434/v1`，使用 `nomic-embed-text`。

```sh
cp config/hound.example.toml config/hound.toml
go run ./cmd/hound -config config/hound.toml
```

启动后可访问：

- 管理界面：`http://127.0.0.1:17890/admin/`
- 就绪检查：`http://127.0.0.1:17890/readyz`
- Prometheus 指标：`http://127.0.0.1:17890/metrics`

## API 示例

提交文档：

```sh
curl http://127.0.0.1:17890/api/v1/documents \
  -H 'Content-Type: application/json' \
  -d '{
    "documents": [{
      "id": "recovery-policy",
      "title": "Replica recovery policy",
      "content": "A restored replica leaves quarantine after checksum verification succeeds."
    }]
  }'
```

接口返回 `202 Accepted`。通过 `/api/v1/tasks` 确认入库完成后执行混合检索：

```sh
curl http://127.0.0.1:17890/api/v1/search/hybrid \
  -H 'Content-Type: application/json' \
  -d '{"query":"When can a restored replica leave quarantine?","top_k":5}'
```

完整接口定义见 [OpenAPI](api/openapi.yaml)。

## Docker

以下配置启动 Hound、Qdrant 和单 GPU `Qwen3-Embedding-4B` TEI 服务：

```sh
cp deploy/hound.example.toml config/hound.toml
docker compose \
  -f deploy/docker-compose.qdrant.yml \
  -f deploy/docker-compose.tei.yml \
  -f deploy/docker-compose.hound.yml \
  up -d --build
```

端口默认绑定到 `127.0.0.1`。环境变量见
[`deploy/.env.example`](deploy/.env.example)；四卡 TEI 配置见
[`deploy/docker-compose.tei-qwen3-4b-4gpu.yml`](deploy/docker-compose.tei-qwen3-4b-4gpu.yml)。

Hound 不内置认证和授权。生产环境应部署在可信网络内，或置于带认证的反向代理
之后。

## 工具

- [Chunk 检查器](cmd/chunker-inspect/README.md)：离线检查预处理、分块和语料质量
- [检索基准](cmd/retrieval-benchmark/README.md)：评估吞吐、延迟和 Recall@K 等指标
- [Wikipedia 导入器](cmd/wikipedia-ingest/README.md)：批量导入 Parquet 数据集
- [Wikipedia 检查器](cmd/wikipedia-inspect/README.md)：检查 Wikipedia 原始语料

## 构建与检查

```sh
go test ./...
go vet ./...
go build -buildvcs=false ./cmd/hound
```

管理界面位于 `internal/webui/static`，无需单独安装前端依赖。

## 许可证

[Apache License 2.0](LICENSE)
