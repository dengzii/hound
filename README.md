# Hound

## 本地运行

需要 Go 1.26.1 或更高版本，以及一个 OpenAI-compatible Embedding 服务。仓库
示例默认连接 `http://127.0.0.1:11434/v1`，模型为 `nomic-embed-text`，可直接
对接 Ollama 的兼容接口。

```sh
go run ./cmd/hound -config config/hound.example.toml
```

启动后访问 `http://127.0.0.1:17890/admin/`，或直接检查服务状态：

```sh
curl http://127.0.0.1:17890/readyz
```

需要长期使用时，将 `config/hound.example.toml` 复制为已被忽略的
`config/hound.toml`，再修改 Endpoint、模型、向量维度和存储驱动。Hound 每次只
读取一份 TOML，不会合并多份配置；未知字段会阻止启动，不会被静默忽略。
已有配置中的显式 `server.listen` 会继续覆盖默认值；从旧版升级时，需将其中的
`8080` 手动改为 `17890`。

## Docker 运行

仓库内的 Compose 配置可同时启动 Hound、Qdrant 和通过 Hugging Face TEI
运行的单 GPU `Qwen3-Embedding-4B`：

```sh
cp deploy/hound.example.toml config/hound.toml
docker compose \
  -f deploy/docker-compose.qdrant.yml \
  -f deploy/docker-compose.tei.yml \
  -f deploy/docker-compose.hound.yml \
  up -d --build
```

端口默认只绑定 `127.0.0.1`。`deploy/.env.example` 列出了端口、路径、镜像和
GPU 的可覆盖项；`deploy/docker-compose.tei-qwen3-4b-4gpu.yml` 提供四卡 TEI
部署示例。

Hound 尚未内置认证和授权。服务应留在可信网络内，或放在带认证的反向代理
之后；管理接口包含数据删除操作，不应直接暴露到公网。

## 入库与检索

提交一份文档：

```sh
curl http://127.0.0.1:17890/api/v1/documents \
  -H 'Content-Type: application/json' \
  -d '{
    "document_type": "document",
    "documents": [{
      "id": "replica-recovery",
      "title": "Replica recovery procedure",
      "content": "A restored replica remains quarantined until checksum verification succeeds. Promote it only after the verification job records a clean result.",
      "metadata": {"source": "operations-handbook"}
    }]
  }'
```

接口返回 `202 Accepted`。通过 `/api/v1/tasks` 或管理界面确认任务完成后，再执行
混合检索：

```sh
curl http://127.0.0.1:17890/api/v1/search/hybrid \
  -H 'Content-Type: application/json' \
  -d '{"query":"When can a restored replica leave quarantine?","top_k":5}'
```

每个命中项都包含 parent 尺度的 `content`，以及由命中 child 组成的 `evidence`
数组，其中保留分数、metadata 和原文区间。过滤条件、数据库操作和完整响应结构
见 [`api/openapi.yaml`](api/openapi.yaml)。

## 构建与检查

```sh
go test ./...
go vet ./...
go build -buildvcs=false ./cmd/hound
```

管理界面直接内嵌 `internal/webui/static`，不需要安装前端依赖或执行构建。修改
JavaScript 后使用 `node --check` 检查语法。

## 许可证

Apache License 2.0，详见 [`LICENSE`](LICENSE)。
