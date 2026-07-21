# Hound

Hound 是一个面向文档语料的检索服务，提供异步入库、向量检索、混合检索、
可选重排和内嵌管理界面。服务使用 OpenAI-compatible Embedding 接口，支持
Chromem、Qdrant 和 MongoDB 向量存储。

## Benchmark

以下 smoke 结果来自仓库根目录的
[`retrieval-benchmark-report.json`](retrieval-benchmark-report.json)。挑战集结果见
[`retrieval-benchmark-challenging-report.json`](retrieval-benchmark-challenging-report.json)。

### 测试环境

| 项目   | 配置                                          |
|------|---------------------------------------------|
| 数据库  | Qdrant 1.18.2， 集合 17,229,632 Points         |
| 测试集  | `wikipedia-zh-smoke.jsonl`，17 条带标注查询        |
| 负载   | `vector,hybrid`；并发 1；重复 3 次；每种模式正式测量 51 个请求 |
| 检索参数 | `top_k=10`，`hnsw_ef=64`，截断点 `1,3,10`        |

### 测试结果

| 模式     |    成功请求 | 错误 |         吞吐量 |      平均延迟 |       p50 |       p95 | p99 / 最大值 |
|--------|--------:|---:|------------:|----------:|----------:|----------:|----------:|
| Vector | 51 / 51 |  0 | 21.66 req/s |  43.85 ms |  43.91 ms |  48.11 ms |  49.59 ms |
| Hybrid | 51 / 51 |  0 |  4.35 req/s | 227.27 ms | 183.07 ms | 481.86 ms | 490.99 ms |

| 模式     | Recall@1 | Recall@3 | Recall@10 | Precision@1 | HitRate@1 | MRR@10 | nDCG@10 |
|--------|---------:|---------:|----------:|------------:|----------:|-------:|--------:|
| Vector |   75.49% |  100.00% |   100.00% |     100.00% |   100.00% | 1.0000 |  0.9953 |
| Hybrid |   54.90% |   91.18% |   100.00% |      76.47% |    76.47% | 0.8627 |  0.8738 |

### 挑战集测试结果

挑战集使用 `cmd/retrieval-benchmark/testdata/wikipedia-zh-challenging.jsonl`， 共 56 条查询， 测试条件与 smoke 基线一致

| 模式     |      成功请求 | 错误 |         吞吐量 |      平均延迟 |       p50 |       p95 |            p99 / 最大值 |
|--------|----------:|---:|------------:|----------:|----------:|----------:|---------------------:|
| Vector | 168 / 168 |  0 | 14.97 req/s |  61.33 ms |  73.58 ms |  82.50 ms |     85.83 / 86.06 ms |
| Hybrid | 168 / 168 |  0 |  2.74 req/s | 360.01 ms | 316.65 ms | 840.85 ms | 1045.19 / 1076.27 ms |

| 模式     | Recall@1 | Recall@3 | Recall@10 | Precision@1 | HitRate@1 | MRR@10 | nDCG@10 |
|--------|---------:|---------:|----------:|------------:|----------:|-------:|--------:|
| Vector |   63.39% |   81.25% |    97.32% |      66.07% |    66.07% | 0.7716 |  0.8095 |
| Hybrid |   45.54% |   80.36% |    96.43% |      46.43% |    46.43% | 0.6501 |  0.7210 |

按数据集难度分组的摘要如下；

| 难度      | Vector p95 | Vector Recall@10 | Hybrid p95 | Hybrid Recall@10 |
|---------|-----------:|-----------------:|-----------:|-----------------:|
| medium  |    75.4 ms |          100.00% |   454.1 ms |          100.00% |
| hard    |    82.5 ms |           96.10% |   964.4 ms |           94.74% |
| extreme |    85.1 ms |          100.00% |   640.1 ms |          100.00% |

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
