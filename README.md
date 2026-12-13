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
| **数据源** | 配置连接器，手动或定时同步外部内容，查询同步结果。 |
| **运维** | 管理租户、服务 Key、模型和存储，查询处理队列与审计日志。 |

```mermaid
flowchart LR
    Client["业务后端 / Agent"] -->|"HTTP + X-API-Key"| Core["Core API + Worker"]
    Core -->|"解析"| Reader["Docreader"]
    Core -->|"元数据和索引"| DB["ParadeDB / PostgreSQL"]
    Core -->|"异步任务"| Redis["Redis"]
    Core -->|"原件与附件"| Storage["本地卷或对象存储"]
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

默认启动 `app`、`docreader`、`postgres` 和 `redis`。仅 App 映射宿主机端口；解析器、数据库和队列留在 Compose 私网。`/health` 返回 `{"status":"ok"}` 表示 HTTP 进程存活，可以继续初始化。可在构建命令前加 `WITH_ANYDOC=0` 跳过可选的进程内 AnyDoc，继续使用 Docreader 解析器。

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
| 模型与数据源配置 | `POST /models` · `GET /datasource/types` · `POST /datasource/:id/sync` | `manage_models` 或 `manage_datasources` |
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

升级时，原实体图谱搜索接口和 `query_knowledge_graph` 工具下线；Wiki 页面关系图仍可用。先核对旧部署的独立追踪与图数据库存储保留策略，再升级部署配置。

### 替换操作与运维接口

先应用迁移：PostgreSQL `000139`、`000140`；SQLite `000054`、`000055`。先升级消费任务的 Worker，再开放替换写入。旧版 Worker 不理解候选版本。下表中 `/api/v1` 已省略，探针除外。

| 入口 | 权限与行为 |
|---|---|
| `PUT /knowledge/:id/source-file` | `ingest`，表单 `file`、`expected_file_hash`、`replacement_id`。成功响应保留 `data`，顶层增加 `operation_id`、`operation_status`。 |
| `GET /operations/:id` | 同一租户、同一服务 Key、仍能访问该库的 `ingest` 调用方；`:id` 是操作编号，不是文档编号。 |
| `GET /knowledge-bases/:id/consistency?after=...` | 归属租户 `manage_kbs`。只读，每页 25 份文档，将 `next_after` 传给下一页，空值表示结束。核对原件、分块、本地索引和租户计量。`unchecked` 表示无法核验，不是文件丢失。 |
| `GET /system/admin/runtime/metrics` | 平台运行时读取或管理权限。进程启动以来阶段调用数、失败数、累计和最大耗时（微秒），队列统计及待清理任务数。 |
| `GET /ready` | 不带 API 前缀。数据库、文件存储、已配置的 Redis 和 DocReader 均就绪时 200，否则 503；结果缓存约 2 秒。`/health` 仅表示存活。 |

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
| `KB_CORE_DATASOURCE_SCHEDULER_ENABLED` | `true` | 启动数据源定时调度器。关闭后保留手工同步接口及已有任务。 |

开关修改后重启 API；关闭的路由返回 404。Wiki 使用库级 `indexing_strategy.wiki_enabled` 和自动生成配置；摘要与问题生成使用文档处理参数独立控制。图片、音频依照文件类型及 VLM、ASR 配置校验。无需额外配置图数据库或外部追踪服务。

## 部署与运维

- **部署选项：** 本地和单机部署用 [Docker Compose](docker-compose.yml)；集群部署见 [Helm 安装指南](helm/README.md)。从同一版本构建 App 和 Docreader，部署时可通过 Compose override 或 Helm 固定镜像摘要。默认检索数据库使用 ParadeDB；自备 PostgreSQL 时确认所需的 `vector`、`pg_search` 扩展及迁移前提。
- **访问边界：** API Key 由调用方服务端持有。浏览器客户端通过自己的后端转发；只支持 MCP 的客户端可由适配器调用 HTTP API。平台巡检单独签发 `--platform --capabilities system_runtime_read` 的 Key。
- **健康与日志：** `/health` 只表示 App HTTP 进程存活，不检查 Docreader、模型或队列。可用平台接口查看任务积压与处理进度；默认访问日志可能包含检索内容片段，应按数据权限管理日志。
- **备份与迁移：** 迁移前暂停写入、排空旧队列，并备份数据库、原件、外部索引和 `SYSTEM_AES_KEY`。复用外部向量库或对象存储时显式配置现有集合和存储前缀。历史 SQL 迁移和版本链保留，旧实例中未完成的队列任务需要在原实例处理。

## 来源与许可

本项目基于上游提交 `2936e44049cb63671a4c3d561b6338b991efe53f`，保留原始版权与许可条款。详见 [LICENSE](LICENSE) 和[第三方声明](THIRD_PARTY_NOTICES.md)。
