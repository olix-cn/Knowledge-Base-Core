# Knowledge Base Core

**面向业务系统和 Agent 的独立内网知识库服务。**

`HTTP API` · `API Key` · `多租户` · `Docker Compose` · `Kubernetes`

[核心能力](#核心能力) · [快速开始](#快速开始) · [初始化](#初始化) · [入库与检索](#入库与检索) · [接口速查](#接口速查) · [部署与运维](#部署与运维)

Knowledge Base Core 负责保存原件、解析文档、构建索引和返回可引用的检索结果。任何支持 HTTP 和自定义请求头的服务端都可以接入。调用方管理终端用户和业务权限，Core 按租户、知识库和 API Key 能力隔离数据。

## 核心能力

| 能力 | 用途 |
| :--- | :--- |
| **文档入库** | 上传文件、从 URL 导入或提交 Markdown；异步解析、分块、索引，支持查看处理阶段和重解析。 |
| **检索与引用** | 按知识库、文档或标签检索；支持关键词、向量和可选重排，返回来源与分块。 |
| **FAQ** | 维护问答条目、批量导入和搜索；可预检导入并下载失败条目报告。 |
| **Wiki** | 维护 Wiki 页面及页面间的链接图。 |
| **Token 用量** | 按知识库、UTC 日期、模型和调用类型统计已上报的 Token。 |
| **Wiki 关系图** | 按页面链接和共同来源生成节点、连线，支持总览、筛选和邻居展开。 |
| **运维** | 管理租户、服务 Key、模型和存储，查询处理队列与审计日志。 |

```mermaid
flowchart LR
    Client["业务后端 / Agent"] -->|"HTTP + X-API-Key"| Core["Core API + Worker"]
    Core -->|"解析"| Reader["Docreader"]
    Core -->|"元数据、Wiki 页面与链接"| DB["PostgreSQL / SQLite"]
    Core -->|"向量和关键词"| Index["Qdrant"]
    Core -->|"异步任务"| Redis["Redis"]
    Core -->|"原件与附件"| Storage["MinIO"]
    Core -->|"向量化、重排等"| Models["模型服务"]
```

## 快速开始

准备 Docker 和支持 `up --wait` 的 Compose。部署完成后，可用 Bash、`curl` 和 `jq` 跟随下面的示例完成首次入库。

```bash
git clone https://github.com/olix-cn/Knowledge-Base-Core.git
cd Knowledge-Base-Core
cp .env.example .env
```

编辑刚复制的 `.env`（[配置模板](.env.example)），填写以下配置：

| 配置 | 说明 |
| :--- | :--- |
| `DB_PASSWORD`、`REDIS_PASSWORD` | 为两个服务分别设置密码。 |
| `SYSTEM_AES_KEY` | 恰好 32 字节，用于加密持久化凭据。例如用 `openssl rand -hex 16` 生成一个值，并随备份妥善保管。 |
| `APP_BIND`、`APP_PORT` | 默认 `127.0.0.1:8080`。跨主机调用时绑定调用方可达的内网地址，或通过内部网关访问。 |
| `KB_CORE_VERSION` | App 和 Docreader 的镜像标签，默认 `0.1.0`。 |

```bash
docker compose build app docreader
docker compose up -d --no-build --wait
curl -fsS http://127.0.0.1:8080/health
```

默认启动 `app`、`docreader`、`postgres`、`redis`、`qdrant` 和 `minio`。首次部署请更换 `.env` 中的 MinIO 凭据。`/health` 表示进程存活，`/ready` 检查运行依赖。可用 `WITH_ANYDOC=0` 跳过可选的进程内 AnyDoc。

## 初始化

### 1. 创建租户和配置 Key

运维 CLI 在 App 容器内执行，输出 JSON。创建 Key 时只返回一次 `token`。下面的示例在同一个终端中运行。

```bash
CORE_URL=http://127.0.0.1:8080
corectl() { docker compose exec -T app knowledge-base-core "$@"; }

TENANT_ID=$(corectl tenant-create --name knowledge-workspace | jq -er '.id')
MODEL_KEY=$(corectl key-create --tenant "$TENANT_ID" --name model-admin \
  --capabilities manage_models | jq -er '.token')
KB_ADMIN_KEY=$(corectl key-create --tenant "$TENANT_ID" --name kb-admin \
  --capabilities manage_kbs | jq -er '.token')
```

### 2. 配置 Embedding 并创建文档库

下例使用 OpenAI 兼容的 Embedding 接口。将地址、模型名和维度改为实际配置，并将服务凭据注入 `EMBEDDING_API_KEY`。模型地址需要从 **App 容器**可达；使用内网模型服务时，按 [`.env.example`](.env.example) 配置出站白名单。

```bash
EMBEDDING_URL=https://embedding.example.internal/v1
EMBEDDING_MODEL=text-embedding-3-small
EMBEDDING_DIM=1536

MODEL_ID=$(
  jq -n --arg name "$EMBEDDING_MODEL" --arg url "$EMBEDDING_URL" \
    --arg key "$EMBEDDING_API_KEY" --argjson dim "$EMBEDDING_DIM" '{
      name: $name, type: "Embedding", source: "remote",
      parameters: {
        provider: "openai", base_url: $url, api_key: $key,
        interfaces: ["embeddings"], embedding_parameters: {dimension: $dim}
      }
    }' |
  curl -fsS "$CORE_URL/api/v1/models" -H "X-API-Key: $MODEL_KEY" \
    -H 'Content-Type: application/json' --data-binary @- |
  jq -er '.data.id'
)

KB_ID=$(
  jq -n --arg model "$MODEL_ID" '{
    name: "示例知识库", type: "document", embedding_model_id: $model
  }' |
  curl -fsS "$CORE_URL/api/v1/knowledge-bases" -H "X-API-Key: $KB_ADMIN_KEY" \
    -H 'Content-Type: application/json' --data-binary @- |
  jq -er '.data.id'
)
```

### 3. 签发限于该知识库的读写 Key

```bash
INGEST_KEY=$(corectl key-create --tenant "$TENANT_ID" --name document-ingest \
  --capabilities ingest --kb-ids "$KB_ID" | jq -er '.token')
RETRIEVE_KEY=$(corectl key-create --tenant "$TENANT_ID" --name document-retrieve \
  --capabilities retrieve --kb-ids "$KB_ID" | jq -er '.token')
```

`retrieve`、`ingest` 和 `download` 需要指定 `--kb-ids` 或显式授予 `--all-kbs`。可用 `--ttl 720h` 设置有效期；`corectl key-list --tenant "$TENANT_ID"` 列出 Key 元数据，`key-revoke --tenant <租户ID> --id <Key ID>` 吊销指定 Key。轮换时先签发并启用新 Key，再吊销旧 Key。

## 入库与检索

**上传。** 使用 multipart 字段 `file`。上传成功后，返回的 `.data.id` 是文档 ID。

```bash
printf '# 设备巡检\n\n示例设备每七天巡检一次。\n' > sample.md
DOC_ID=$(
  curl -fsS "$CORE_URL/api/v1/knowledge-bases/$KB_ID/knowledge/file" \
    -H "X-API-Key: $INGEST_KEY" -F 'file=@sample.md' \
    -F 'process_config={"summary_enabled":false}' |
  jq -er '.data.id'
)
```

**等待索引。** 入库任务异步执行。轮询阶段接口，等到 `.data.parse_status` 为 `completed` 后再检索；若失败，可在阶段详情中查看原因。

```bash
curl -fsS "$CORE_URL/api/v1/knowledge/$DOC_ID/stages" \
  -H "X-API-Key: $RETRIEVE_KEY" | jq '.data'
```

**检索。** 下例只查刚上传的文档，并关闭可选的重排。`.data` 返回命中的分块及来源，`.meta.rerank` 提供重排诊断。

```bash
jq -n --arg id "$DOC_ID" '{
  query: "设备多久巡检一次？", knowledge_ids: [$id], rerank: {enabled: false}
}' |
curl -fsS "$CORE_URL/api/v1/knowledge-search" \
  -H "X-API-Key: $RETRIEVE_KEY" -H 'Content-Type: application/json' \
  --data-binary @- | jq .
```

整库检索使用 `knowledge_base_ids`；同时传入知识库和文档 ID 时取并集。调用方应先按用户权限算出可检索范围；授权范围为空时直接返回空结果。请求范围还必须落在 Core Key 授权内。`resource://` 引用通过对应知识库的文件接口鉴权读取。

## 接口速查

表中路径统一以 `/api/v1` 为前缀。业务请求通过 `X-API-Key` 鉴权；调用方按 HTTP 状态判断成功或失败，例如 `401` 表示凭据无效或缺失，`403` 表示操作或资源超出授权。

| 用途 | 典型接口 | Key 能力 |
| :--- | :--- | :--- |
| 知识库管理 | `POST /knowledge-bases` · `PUT /knowledge-bases/:id` · `DELETE /knowledge-bases/:id/knowledge` | `manage_kbs` |
| 列出知识库、查看阶段 | `GET /knowledge-bases` · `GET /knowledge/:id/stages` | `retrieve` |
| 上传、重解析、取消 | `POST /knowledge-bases/:id/knowledge/file` · `POST /knowledge/:id/reparse` · `POST /knowledge/:id/cancel-parse` | `ingest` |
| 检索、分块及引用文件 | `POST /knowledge-search` · `GET /chunks/:knowledge_id` · `GET /knowledge-bases/:id/files?file_path=…` | `retrieve` |
| 原件预览与下载 | `GET /knowledge/:id/preview` · `GET /knowledge/:id/download` | `download` |
| FAQ 搜索与导入 | `POST /knowledge-bases/:id/faq/search` · `POST /knowledge-bases/:id/faq/entries` · `GET /faq/import/progress/:task_id` | 读取 `retrieve`；导入 `ingest`；对应库的读、写 Key 均可查导入进度及失败报告。 |
| Wiki 查询 | `GET /knowledgebase/:id/wiki/pages` · `GET /knowledgebase/:id/wiki/graph` | `retrieve` |
| 知识库 Token 用量 | `GET /knowledge-bases/:id/token-usage` | `manage_kbs` |
| 模型配置 | `POST /models` | `manage_models` |
| 知识库活动 | `GET /knowledge-bases/:id/activity` | `manage_kbs` |
| 平台队列和文档任务 | `GET /system/admin/runtime/queues` · `GET /system/admin/runtime/documents` | 平台 `system_runtime_read` |

FAQ 需要 `type: "faq"` 的知识库。自动生成 Wiki 和摘要等功能按需配置模型。

### 知识库 Token 用量

```bash
curl -fsS "$CORE_URL/api/v1/knowledge-bases/$KB_ID/token-usage?from=2026-12-01&to=2026-12-13" \
  -H "X-API-Key: $KB_ADMIN_KEY"
```

按 UTC 自然日查询，`from` 和 `to` 均含当天，格式 `YYYY-MM-DD`。默认以今天为截止日，向前取共 30 天，最多 366 天。使用归属租户有该库管理权限的服务 Key。`data.totals` 返回 `calls`、`unreported_calls`、`input_tokens`、`output_tokens`、`total_tokens`；`data.breakdown` 按 `day`、`kind`、`model` 细分。没有记录时总计为零、明细为空。

从安装用量表且启用新版 API 和 Worker 后开始记录，不回填历史数据。按模型响应统计，重试收到的新响应独立计数。仅有总数时不推算输入输出；没有可用计数的响应计入 `unreported_calls`。多库共用且不能唯一归属的调用不摊入单库。外部业务系统自行发起的模型调用不在统计范围。计量写入失败记录告警，不阻断业务；本接口供运行分析使用。

### 普通检索与关系查询

`POST /api/v1/knowledge-search`、`POST /api/v1/knowledge-bases/:id/hybrid-search` 和 `search_knowledge` 按配置通过 Qdrant 执行向量和关键词检索，可选重排。开启 Wiki 后，普通检索也不会自动沿页面链接扩展结果。

原版 WeKnora 的知识问答流程在启用 Neo4j 和知识库实体抽取后，可以从问题中识别实体，并把关联分块与普通检索结果合并。独立 Core 的普通检索从未接入这个步骤。裁剪前，调用方可单独请求 `graph-search`，Agent 也可调用 `query_knowledge_graph`。本版已移除这两个入口和独立实体抽取任务，保留 Wiki 关系图。

二期将单独评估工程关系检索。以“哪些设备使用了某型号轴承”为例，先用 Teamcenter 的 BOM、装配关系和零件属性核对使用位置，再与文档检索结果对照，评估正确命中、版本一致性、权限隔离和查询耗时。

### Wiki 关系图接入

YHSJ 后端使用有该库 `retrieve` 权限的服务 Key 调用 `GET /api/v1/knowledgebase/{kb_id}/wiki/graph`。`kb_id` 取授权后的 Core 库 ID。开启 `indexing_strategy.wiki_enabled` 后，图形页面可直接读取已有 Wiki 内容。没有页面的库会返回空图。设置 `wiki_config.auto_generate=false` 可关闭自动生成，保留手工建页和图形浏览。

| 页面操作 | 请求（相对于 `/api/v1/knowledgebase/{kb_id}/wiki`） |
|---|---|
| 首次打开 | `GET /graph?mode=overview&limit=500` |
| 展开节点 | `GET /graph?mode=ego&center=concept%2Fquartz&depth=2` |
| 按类型筛选 | `GET /graph?types=entity,concept,summary` |
| 搜索页面 | `GET /search?q=Quartz&limit=10`，从 `pages` 中选择一个 `slug` 作为 `center` |
| 点击查看详情 | `GET /pages/concept/quartz`，保留 `slug` 里的路径分隔符 |
| 查看统计 | `GET /stats` |

`overview` 默认展示连接数较高的页面。`ego` 必须提供中心页面 `center`，使用完整 `slug`，按查询参数编码。`depth` 默认 1，最大 3。`limit` 默认 500，最大 2000。`types` 用逗号分隔，可选 `entity`、`concept`、`summary`、`synthesis`、`comparison`、`index`。默认隐藏导航索引页。

接口直接返回下列结构。节点以库内唯一的 `slug` 标识。手工页面中的 `[[entity/glass|Glass]]` 会建立链接。系统也会根据文档来源补充摘要页与相关页面之间的连线。`entity` 是 Wiki 页面类型，显示它无需独立的实体抽取服务。

```json
{
  "nodes": [
    {"slug":"concept/quartz","title":"Quartz","page_type":"concept","link_count":1},
    {"slug":"entity/glass","title":"Glass","page_type":"entity","link_count":1}
  ],
  "edges": [{"source":"concept/quartz","target":"entity/glass"}],
  "meta": {"mode":"overview","total":2,"returned":2,"truncated":false}
}
```

前端展开时按 `slug` 合并节点，按有向的 `(source, target)` 合并连线。`link_count` 是完整图中的不同邻居数。`meta.truncated` 表示当前只返回部分节点。`overview` 的 `total` 按类型筛选后计数，`ego` 的 `total` 按全库计数，另返回 `center` 和 `depth`。

### 增强配置

上传时 `process_config` 可以传 `{"summary_enabled":false}`。摘要开关同时控制表格摘要，DuckDB 继续用于表格处理。问题生成、自动标签、画像、OCR、VLM、ASR 和 Wiki 按各自配置启用。Ollama 仅用于推理，模型需预先安装。

处理进度统一使用 `GET /knowledge/:id/stages`，混合检索统一使用 `POST /knowledge-bases/:id/hybrid-search`。已移除数据源连接器、同步任务、实体抽取调试和 Ollama 管理接口。

### 替换操作与运维接口

先将 PostgreSQL 更新到 `000141`，SQLite 更新到 `000056`。先升级消费任务的 Worker，再开放替换写入。旧版 Worker 不理解候选版本。下表中 `/api/v1` 已省略，探针除外。

| 入口 | 权限与行为 |
|---|---|
| `PUT /knowledge/:id/source-file` | `ingest`，表单 `file`、`expected_file_hash`、`replacement_id`。成功响应保留 `data`，顶层增加 `operation_id`、`operation_status`。 |
| `GET /operations/:id` | 同一租户、同一服务 Key、仍能访问该库的 `ingest` 调用方；`:id` 是操作编号，不是文档编号。 |
| `GET /knowledge-bases/:id/consistency?after=...` | 归属租户 `manage_kbs`。只读，每页 25 份文档，将 `next_after` 传给下一页，空值表示结束。核对原件、分块、Qdrant 点数和租户计量。`unchecked` 表示无法核验，不是文件丢失。 |
| `GET /system/admin/runtime/metrics` | 平台运行时读取或管理权限。进程启动以来阶段调用数、失败数、累计和最大耗时（微秒），队列统计及待清理任务数。 |
| `GET /ready` | 不带 API 前缀。数据库、MinIO、Qdrant、已配置的 Redis 和 DocReader 均就绪时 200，否则 503；结果缓存约 2 秒。`/health` 仅表示存活。 |

替换请求的标识应由调用方生成。相同 Key、文档、标识及相同的基准哈希、文件名和字节只对应一次操作。修改输入后沿用标识会返回 409。网络中断后可原样重发；修正内容或明确失败后重新提交应使用新标识。旧的业务专用标记只用于兼容历史重放。

```bash
result=$(curl -fsS -X PUT "$CORE_URL/api/v1/knowledge/$DOC_ID/source-file" \
  -H "X-API-Key: $INGEST_KEY" -F "file=@manual.pdf" \
  -F "expected_file_hash=$OLD_HASH" -F "replacement_id=$REQUEST_ID")
op=$(jq -er '.operation_id' <<<"$result")
curl -fsS "$CORE_URL/api/v1/operations/$op" -H "X-API-Key: $INGEST_KEY"
```

`accepted`、`processing` 仅表示受理或处理中；`published` 表示新原件和基础索引已切换，或相同文件无需再次发布。`failed`、`cancelled` 表示该操作没有发布，不能据此认定旧版不可用。摘要、Wiki 等后续处理查看原文档处理进度。发布事务登记待清理原件与旧分块向量，首次尝试后由现有维护任务扫描重试；保持 `KB_CORE_HOUSEKEEPING_ENABLED` 开启。停用前先核对 `cleanup_pending`。

### 独立服务配置

| 变量 | 默认 | 影响 |
|---|---|---|
| `KB_CORE_SEARCH_CONCURRENCY` | `4` | 每个请求允许同时执行的查询向量和混合召回调用数，1 至 64，超出范围回到默认。 |
| `KB_CORE_AGENT_TOOLS_ENABLED` | `true` | 注册工具和 Wiki 问题反馈入口。关闭时普通 `/knowledge-search` 仍可用。 |
| `KB_CORE_INITIALIZATION_ENABLED` | `true` | 注册初始化接口；已有部署可在完成配置后关闭。 |
| `KB_CORE_CHUNK_PREVIEW_ENABLED` | `true` | 注册分块预览调试入口。 |
| `RETRIEVE_DRIVER` | `qdrant` | 唯一检索引擎。配置 `QDRANT_HOST`、`QDRANT_PORT`（默认 6334）和 `QDRANT_COLLECTION`。 |
| `STORAGE_TYPE` | `minio` | 唯一对象存储。配置 `MINIO_ENDPOINT`、`MINIO_ACCESS_KEY_ID`、`MINIO_SECRET_ACCESS_KEY`、`MINIO_BUCKET_NAME` 和 `MINIO_USE_SSL`。 |

开关修改后重启 API；关闭的路由返回 404。Wiki 使用库级 `indexing_strategy.wiki_enabled` 和自动生成配置；摘要与问题生成使用文档处理参数独立控制。图片、音频依照文件类型及 VLM、ASR 配置校验。无需额外配置图数据库或外部追踪服务。

## 部署与运维

- **部署选项** 使用 [Docker Compose](docker-compose.yml) 或 [Helm](helm/README.md)。PostgreSQL 或 SQLite 保存业务数据。Compose 继续使用原数据库镜像，便于沿用已有迁移链。
- **访问边界：** API Key 由调用方服务端持有。浏览器客户端通过自己的后端转发；只支持 MCP 的客户端可由适配器调用 HTTP API。平台巡检单独签发 `--platform --capabilities system_runtime_read` 的 Key。
- **健康与日志：** `/health` 只表示 App HTTP 进程存活，不检查 Docreader、模型或队列。可用平台接口查看任务积压与处理进度；默认访问日志可能包含检索内容片段，应按数据权限管理日志。
### 存储升级

1. 在旧版本暂停写入并排空队列，包括数据源同步和实体抽取任务。备份关系库、原件、索引和 `SYSTEM_AES_KEY`。历史迁移和旧表保留。
2. 在隔离环境迁移。已用 MinIO 和 Qdrant 的部署需核对桶、路径、实例绑定和集合前缀。其他存储先从旧服务导出原件、附件、标签和库配置，再在新库中配置 MinIO 与 Qdrant，重新导入并更新业务系统的库和文档映射。仅复制文件或改环境变量无法转换旧路径与索引。
3. 先执行数据库迁移并升级 Worker，再恢复写入。旧向量索引需重建。切换前抽查原件下载、`/consistency`、检索命中和 Wiki 页面链接。保留旧卷和旧服务配置以便回退。

## 来源与许可

本项目基于上游提交 `2936e44049cb63671a4c3d561b6338b991efe53f`，保留原始版权与许可条款。详见 [LICENSE](LICENSE) 和[第三方声明](THIRD_PARTY_NOTICES.md)。
