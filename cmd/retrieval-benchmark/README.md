# 检索基准测试

## 工具说明

`retrieval-benchmark` 测量正在运行的 Hound 服务，而不是进程内 mock。它支持
向量检索和混合检索、多种并发级别以及带标注的 JSONL 查询。报告包含：

- 请求吞吐量和错误率；
- 延迟 min/mean/p50/p95/p99/max；
- Recall@K、Precision@K、HitRate@K、MRR@K 和二值 nDCG@K；
- HTTP 状态码计数和数量受限的错误示例；
- 按数据集 `difficulty` 和 `tags` 分组的质量与延迟；
- 可选的机器可读 JSON 输出。

在仓库根目录运行：

```shell
go run ./cmd/retrieval-benchmark \
  -service-url http://192.168.0.18:8080 \
  -modes vector,hybrid \
  -concurrency 1 \
  -hnsw-ef 64 \
  -top-k 10 \
  -cutoffs 1,3,10 \
  -repeat 3 \
  -warmup 1 \
  -timeout 30s \
  -json-output ./retrieval-benchmark-report.json \
  -dataset ./cmd/retrieval-benchmark/testdata/wikipedia-zh-smoke.jsonl
```

`-warmup 1` 会在正式测量前对每种模式的每条查询各执行一次，用于打开延迟加载的
Bleve 集合并预热常用 Qdrant 页面。需要测试冷启动延迟时使用 `-warmup 0`。每个
测量场景中的请求会使用固定随机种子打乱顺序。

未指定 `-top-k` 时，最大的截断点会作为 `top_k`。正数 `-hnsw-ef` 会覆盖
Hound 部署配置中的默认值。混合检索默认使用 `vector_weight=0.7` 和
`keyword_weight=0.3`，并关闭查询理解和 rerank。

## 数据集格式

JSONL 中每个非空行表示一条查询：

```json
{"id":"mirage","query":"海市蜃楼形成的物理原因","intent":"factoid","difficulty":"medium","tags":["science","factoid"],"relevant":[{"document_id":"optional-stable-id","titles":["海市蜃楼"]}]}
```

`relevant` 是相关性标注列表。返回结果满足以下任一条件时匹配一条标注：
`document_id` 相同，或 `metadata.title`、`metadata.wikipedia_title`、
`metadata.entity_name` 在空白和大小写归一化后等于任一标题别名。每条标注最多
匹配一次，因此同一文档返回多个 parent 不会虚增质量指标。

Recall 和 Precision 的完整性取决于标注。随工具提供的 Wikipedia smoke 数据集只
包含少量明显相关的文章，适合回归和并发检查，但其 Precision@K 不能代替完整的
人工 qrels。生产模型对比应为每条查询补充稳定的文档 ID 和所有经判断相关的文档。

两个内置数据集用途不同：

- `wikipedia-zh-smoke.jsonl` 是规模较小且稳定的并发与回归基线；
- `wikipedia-zh-challenging.jsonl` 覆盖别名、实体名省略、歧义词、否定语境、
  拼写错误、繁体中文、中英混合、长多线索问题和极短边界查询。

挑战集用例包含 `difficulty`（`medium`、`hard` 或 `extreme`）以及一个或多个
`tags`。JSON 报告将这些聚合写入 `scenarios[].slices`，文本报告则在最大的
截断点输出这些数据。smoke 与 challenge 数据集应分别运行，避免 challenge 样本
组成变化掩盖稳定 smoke 基线中的回归。

失败请求按质量得分 0 计入统计，避免负载下的超时或 HTTP 错误让 Recall@K 看起来
虚高。
