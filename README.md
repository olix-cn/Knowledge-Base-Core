# Knowledge Base Core

[![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![Docker Compose](https://img.shields.io/badge/Docker-Compose-2496ED?logo=docker&logoColor=white)](docker-compose.yml)
[![Helm](https://img.shields.io/badge/Helm-Chart-0F1689?logo=helm&logoColor=white)](helm/README.md)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

**可私有部署的知识库后端，为业务系统和 Agent 提供文档入库、混合检索和来源引用。**

设备手册入库后，用「设备多久巡检一次？」发起检索，即可取回相关段落、原文件名和文档 ID。业务系统可以直接展示搜索结果，也可以把这些段落交给模型生成带出处的回答。

[快速开始](#快速开始) · [初始化](#初始化) · [入库与检索](#入库与检索) · [接口速查](#接口速查) · [开发与贡献](#开发与贡献) · [离线安装](INSTALL.md) · [运维手册](OPERATIONS.md)

## 核心能力

| 场景 | Core 提供的能力 |
| --- | --- |
| 文档入库 | 上传文件、导入 URL 或提交 Markdown；异步解析、分块、索引，查看每个阶段的进度与失败原因 |
| 检索与引用 | 组合关键词与向量检索，按知识库、文档或标签限定范围，可选重排；返回命中内容和来源位置 |
| FAQ 与 Wiki | 批量导入问答对、维护相似问法；管理 Wiki 页面、修订记录和页面关系图 |
| Agent 接入 | 通过 HTTP 调用 `search_knowledge`、`read_document`、`list_documents`、`wiki_search` 等工具 |
| 数据维护 | 保留文档 ID 替换原件，查询替换进度，核对原件、分块与索引的一致性 |
| 多租户管理 | 按租户、服务 Key 能力和知识库范围控制访问，查看审计日志、任务队列和模型用量 |

## 快速开始

| 你的环境 | 从这里开始 |
| --- | --- |
| 已有 Core 地址、知识库 ID 和检索 Key | [直接发起检索](#直接检索) |
| 有源码，可以联网构建镜像 | [从源码启动](#从源码启动) |
| 收到独立部署离线包 | [离线安装指南](INSTALL.md) · [同机部署向量和重排模型](INSTALL.md#tei) |
| 使用 Kubernetes | [Helm 部署指南](helm/README.md) |
| 使用 YHSJ 公司安装包 | 公司包已包含并初始化 Core，按随包指南安装即可。单独部署 Core 时见[外置服务接入](OPERATIONS.md#yhsj) |

### 直接检索

在业务后端设置 `CORE_URL`（服务根地址，不含 `/api/v1`）、`KB_ID` 和 `RETRIEVE_KEY`。以下示例在 Bash 中执行，需安装 `curl` 和 `jq`。

```bash
jq -n --arg kb "$KB_ID" '{
  query: "设备多久巡检一次？",
  knowledge_base_ids: [$kb],
  match_count: 3
}' | curl -fsS "$CORE_URL/api/v1/knowledge-search" \
  -H "X-API-Key: $RETRIEVE_KEY" \
  -H 'Content-Type: application/json' --data-binary @- |
  jq '.data[] | {knowledge_id, knowledge_filename, content, score}'
```

示例命中（仅展示选取的字段）：

```json
{
  "knowledge_id": "doc-example",
  "knowledge_filename": "sample.md",
  "content": "示例设备每七天巡检一次。",
  "score": 0.87
}
```

> [!IMPORTANT]
> 服务 Key 只交给受信任的后端。调用方负责用户登录和业务授权，Core 再校验服务 Key 的租户、能力和知识库范围。用户没有可访问的资料时，调用方应直接返回空结果。

### 从源码启动

准备 Linux x86-64 主机、Docker Engine、Docker Compose、Make 及[主机工具](OPERATIONS.md#host)。首次构建需要下载镜像和依赖。完成向量检索还需要一个从 `app` 容器可访问的 Embedding 服务。

```bash
git clone https://github.com/olix-cn/Knowledge-Base-Core.git
cd Knowledge-Base-Core
```

1. 在仓库根目录按[首次生成配置](INSTALL.md#env)创建 `.env`。已有部署请保留原文件，尤其是 `SYSTEM_AES_KEY`。
2. 使用内网模型时，按[配置说明](OPERATIONS.md#env)将实际模型主机加入 `SSRF_WHITELIST`。容器中的 `127.0.0.1` 指向容器自身。
3. 构建并启动默认服务：

```bash
make docker-build-all
make docker-run

CORE_URL=http://127.0.0.1:8080
curl -fsS "$CORE_URL/health"
curl -fsS "$CORE_URL/ready"
```

`/health` 返回 `{"status":"ok"}` 表示进程存活。`/ready` 返回 HTTP 200 表示依赖就绪，503 时查看[故障排查](OPERATIONS.md#help)。首次启动后，继续[初始化](#初始化)，再用一份文档验证[入库与检索](#入库与检索)。

## 系统架构

默认部署包含六个服务。`app` 同时运行 HTTP API 和后台任务，业务系统负责用户界面、会话及回答生成。Core 提供服务端接口，没有独立的员工登录页面。

```mermaid
flowchart LR
    Client["业务后端 / Agent"] -->|"HTTP · X-API-Key"| App["Core API + Worker"]
    App -->|"解析文档"| Reader["DocReader"]
    App -->|"元数据、分块、Wiki"| DB[("PostgreSQL")]
    App -->|"异步任务"| Queue[("Redis")]
    App -->|"原件与附件"| Storage[("MinIO")]
    App -->|"向量与关键词索引"| Index[("Qdrant")]
    App -->|"向量化、重排、内容生成"| Models["模型服务（另行配置）"]
```

基础检索示例只需向量模型。重排、摘要、问题生成、自动 Wiki、OCR、图像理解和语音识别按需配置。文档解析支持的格式及参数见 [DocReader](docreader/README.md)。

## 初始化

以下步骤面向**新建的独立实例**。在部署目录的同一个 Bash 终端按顺序执行，遇到错误先停止。已有租户、模型或知识库时，复用对应 ID 和服务 Key，跳过已完成的步骤。

### 1. 创建租户和管理 Key

```bash
set -o pipefail
CORE_URL=${CORE_URL:-http://127.0.0.1:8080}
corectl() { docker compose exec -T app knowledge-base-core "$@"; }
corectl tenant-list
```

确认需要新建业务空间后，再创建租户并分别签发模型管理和知识库管理 Key。`key-create` **只在创建时返回一次 `token`**，请及时存入密钥管理系统。

```bash
TENANT_ID=$(corectl tenant-create --name knowledge-workspace | jq -er '.id')
MODEL_KEY=$(corectl key-create --tenant "$TENANT_ID" --name model-admin \
  --capabilities manage_models | jq -er '.token')
KB_ADMIN_KEY=$(corectl key-create --tenant "$TENANT_ID" --name kb-admin \
  --capabilities manage_kbs | jq -er '.token')
```

<a id="first-model"></a>

### 2. 登记向量模型并创建文档库

先设置 `EMBEDDING_URL`、`EMBEDDING_MODEL`、`EMBEDDING_DIM`。下例适用于[配套 TEI 部署](OPERATIONS.md#tei)；使用其他兼容 OpenAI Embeddings 接口的服务时，替换为实际地址、模型名和输出维度。如需认证，请通过环境变量注入 `EMBEDDING_API_KEY`。

```bash
EMBEDDING_URL=${EMBEDDING_URL:-http://tei-embedding:80/v1}
EMBEDDING_MODEL=${EMBEDDING_MODEL:-BAAI/bge-m3}
EMBEDDING_DIM=${EMBEDDING_DIM:-1024}
export EMBEDDING_API_KEY

MODEL_ID=$(
  jq -n --arg name "$EMBEDDING_MODEL" --arg url "$EMBEDDING_URL" \
    --argjson dim "$EMBEDDING_DIM" '{
      name: $name, type: "Embedding", source: "remote",
      parameters: {
        provider: "openai", base_url: $url, api_key: (env.EMBEDDING_API_KEY // ""),
        interfaces: ["embeddings"], embedding_parameters: {dimension: $dim}
      }
    }' |
  curl -fsS "$CORE_URL/api/v1/models" -H "X-API-Key: $MODEL_KEY" \
    -H 'Content-Type: application/json' --data-binary @- |
  jq -er '.data.id'
)

KB_ID=$(
  jq -n --arg model "$MODEL_ID" '{
    name: "设备手册", type: "document", embedding_model_id: $model
  }' |
  curl -fsS "$CORE_URL/api/v1/knowledge-bases" -H "X-API-Key: $KB_ADMIN_KEY" \
    -H 'Content-Type: application/json' --data-binary @- |
  jq -er '.data.id'
)
```

### 3. 签发限定范围的服务 Key

```bash
INGEST_KEY=$(corectl key-create --tenant "$TENANT_ID" --name document-ingest \
  --capabilities ingest --kb-ids "$KB_ID" | jq -er '.token')
RETRIEVE_KEY=$(corectl key-create --tenant "$TENANT_ID" --name document-retrieve \
  --capabilities retrieve --kb-ids "$KB_ID" | jq -er '.token')
```

`ingest`、`retrieve`、`download` 分别控制入库、检索和原件下载。签发时用 `--kb-ids` 指定范围，只有确需访问整个租户时才用 `--all-kbs`。可用 `--ttl 720h` 设置有效期。轮换时先启用新 Key，再用 `key-revoke` 吊销旧 Key。详见 [CLI 命令](cmd/server/operator.go)。

## 入库与检索

**上传示例文档。** 下面通过标准输入提交一份 Markdown 文件，关闭摘要生成。返回的 `DOC_ID` 用于跟踪处理进度和限定检索范围。

```bash
DOC_ID=$(
  printf '# 设备巡检\n\n示例设备每七天巡检一次。\n' |
  curl -fsS "$CORE_URL/api/v1/knowledge-bases/$KB_ID/knowledge/file" \
    -H "X-API-Key: $INGEST_KEY" -F 'file=@-;filename=sample.md' \
    -F 'process_config={"summary_enabled":false}' |
  jq -er '.data.id'
)
```

**查看处理进度。** 上传成功表示已受理。重复执行下方查询，直到 `parse_status` 为 `completed`。若处理失败，查看 `last_error` 和对应阶段的日志。

```bash
curl -fsS "$CORE_URL/api/v1/knowledge/$DOC_ID/stages" \
  -H "X-API-Key: $RETRIEVE_KEY" |
  jq '.data | {parse_status, current_stage, last_error}'
```

**只检索刚上传的文档。** 检查返回的 `knowledge_id` 是否与 `DOC_ID` 一致、原文件名是否为 `sample.md`、内容是否包含「每七天」。

```bash
jq -n --arg id "$DOC_ID" '{
  query: "设备多久巡检一次？", knowledge_ids: [$id], rerank: {enabled: false}
}' | curl -fsS "$CORE_URL/api/v1/knowledge-search" \
  -H "X-API-Key: $RETRIEVE_KEY" \
  -H 'Content-Type: application/json' --data-binary @- |
  jq '{hits: [.data[] | {knowledge_id, knowledge_filename, content}], rerank: .meta.rerank}'
```

仅查指定文档时只传 `knowledge_ids`。同时传入 `knowledge_base_ids` 和 `knowledge_ids` 且未按标签过滤时，两者取并集；传入整库 ID 会扩大检索范围。重排接入与诊断见[模型验收](OPERATIONS.md#init)。

## 接口速查

下表路径均相对 `/api/v1`，请求头为 `X-API-Key: <服务 Key>`。`401` 表示凭据缺失或无效，`403` 表示能力或访问范围不足。

| 操作 | 方法与路径 | 所需能力 |
| --- | --- | --- |
| 配置模型 | `POST /models` | `manage_models` |
| 创建、修改、删除知识库 | `POST /knowledge-bases` · `PUT /knowledge-bases/:id` · `DELETE /knowledge-bases/:id` | `manage_kbs` |
| 列出知识库、查看文档处理阶段 | `GET /knowledge-bases` · `GET /knowledge/:id/stages` | `retrieve` |
| 上传文件、导入 URL、提交 Markdown | `POST /knowledge-bases/:id/knowledge/{file,url,manual}` | `ingest` |
| 重解析、取消解析 | `POST /knowledge/:id/reparse` · `POST /knowledge/:id/cancel-parse` | `ingest` |
| 跨库检索、单库混合检索 | `POST /knowledge-search` · `POST /knowledge-bases/:id/hybrid-search` | `retrieve` |
| 查看分块、读取引用文件 | `GET /chunks/:knowledge_id` · `GET /knowledge-bases/:id/files?file_path=…` | `retrieve` |
| 预览、下载原件 | `GET /knowledge/:id/preview` · `GET /knowledge/:id/download` | `download` |
| 搜索、导入 FAQ | `POST /knowledge-bases/:id/faq/search` · `POST /knowledge-bases/:id/faq/entries` | `retrieve` / `ingest` |
| 查询 Wiki 页面和关系图 | `GET /knowledgebase/:id/wiki/pages` · `GET /knowledgebase/:id/wiki/graph` | `retrieve` |
| 调用只读知识工具 | `POST /knowledge-tools/:tool` | `retrieve` |
| 替换原件、查询操作 | `PUT /knowledge/:id/source-file` · `GET /operations/:id` | `ingest` |
| 查看用量、活动和一致性 | `GET /knowledge-bases/:id/{token-usage,activity,consistency}` | `manage_kbs` |
| 查看队列、文档任务和运行指标 | `GET /system/admin/runtime/{queues,documents,metrics}` | 平台 `system_runtime_read` |

`:id` 代表对应资源的 ID，花括号内的路径任选其一。完整路径与访问控制见 [路由注册](internal/router/router.go)、[知识接口](internal/router/routes_knowledge.go)、[模型与存储接口](internal/router/routes_infra.go) 和 [Agent 工具定义](internal/knowledgetools/contract.go)。

<details>
<summary>FAQ、Wiki 关系图与引用文件</summary>

- FAQ 使用 `type: "faq"` 的知识库。用对应库的 `retrieve` 或 `ingest` Key 查询 `GET /faq/import/progress/:task_id`，在路径后追加 `/failed-entries` 下载失败报告。
- Wiki 使用 `indexing_strategy.wiki_enabled` 开启。设置 `wiki_config.auto_generate=false` 可保留手工建页和图形浏览。普通检索不会自动沿页面链接扩展。
- `resource://` 引用由业务后端通过对应知识库的文件接口读取。下载原件需单独授予 `download`。

Wiki 路径前缀为 `/api/v1/knowledgebase/:kb_id/wiki`，其中 `knowledgebase` 为单数。

| 目的 | 请求 |
| --- | --- |
| 查看总览 | `GET /graph?mode=overview&limit=500` |
| 展开邻居 | `GET /graph?mode=ego&center=concept%2Fquartz&depth=2` |
| 按页面类型筛选 | `GET /graph?types=entity,concept,summary` |
| 搜索并查看页面 | `GET /search?q=Quartz&limit=10` · `GET /pages/concept/quartz` |
| 查看统计 | `GET /stats` |

关系图直接返回 `nodes`、`edges`、`meta`。按库内唯一的 `slug` 合并节点，按有向的 `(source, target)` 合并边。`meta.truncated` 表示结果有截断。`depth` 默认 1、最大 3；`limit` 默认 500、最大 2000。

</details>

<details>
<summary>替换原件与一致性核对</summary>

准备当前原件哈希 `OLD_HASH`、本次操作的唯一标识 `REQUEST_ID` 和新文件 `manual.pdf`。使用同一服务 Key 提交和查询操作：

```bash
result=$(curl -fsS -X PUT "$CORE_URL/api/v1/knowledge/$DOC_ID/source-file" \
  -H "X-API-Key: $INGEST_KEY" -F 'file=@manual.pdf' \
  -F "expected_file_hash=$OLD_HASH" -F "replacement_id=$REQUEST_ID")
op=$(jq -er '.operation_id' <<<"$result")
curl -fsS "$CORE_URL/api/v1/operations/$op" -H "X-API-Key: $INGEST_KEY"
```

网络中断时可用相同标识和原始输入重试。修改输入后复用标识会返回 `409`。`accepted`、`processing` 表示尚未发布；`published` 表示已切换或内容相同；`failed`、`cancelled` 表示此次操作没有发布。摘要和 Wiki 等后续任务仍通过文档阶段接口查看。

`GET /knowledge-bases/:id/consistency` 每页核对 25 份文档。将 `next_after` 作为下一次请求的 `after`，直到为空。`unchecked` 表示未能核验。保持 `KB_CORE_HOUSEKEEPING_ENABLED` 开启以重试清理旧原件和索引。

</details>

<details>
<summary>模型用量与服务开关</summary>

`GET /knowledge-bases/:id/token-usage?from=2026-12-01&to=2026-12-13` 按 UTC 自然日统计，包含起止日期，默认最近 30 天，最多 366 天。`data.totals` 返回汇总，`data.breakdown` 按日期、调用类型和模型细分。未上报用量的调用记录在 `unreported_calls`，无法归属单库的调用和外部系统自行发起的调用不计入本库。

| 配置项 | 默认值 | 作用 |
| --- | --- | --- |
| `KB_CORE_SEARCH_CONCURRENCY` | `4` | 单次请求的检索并发上限，可设为 1–64 |
| `KB_CORE_AGENT_TOOLS_ENABLED` | `true` | 知识工具和 Wiki 问题反馈入口 |
| `KB_CORE_INITIALIZATION_ENABLED` | `true` | 初始化接口 |
| `KB_CORE_CHUNK_PREVIEW_ENABLED` | `true` | 分块预览接口 |

更改后重启 API。关闭模块后对应路由返回 `404`。关闭知识工具仍可使用 `/knowledge-search`。

</details>

## 部署与运维

默认仅在宿主机 `127.0.0.1:8080` 提供 API。跨主机访问建议通过 HTTPS 反向代理，只允许授权业务后端访问。日志可能包含检索文本和文档信息，请限制访问并在分享前脱敏。

[配置模板](.env.example) · [服务与端口](OPERATIONS.md#host) · [备份与恢复](OPERATIONS.md#backup) · [故障排查](OPERATIONS.md#help) · [术语表](GLOSSARY.md)

### 存储升级

1. 暂停写入、排空队列，备份 `.env`、数据库、MinIO、Qdrant 和 Redis。保留原 `SYSTEM_AES_KEY` 和可回退的旧版本。
2. 在隔离环境核对桶、路径、集合前缀及存储绑定。迁移其他存储时，先导出原件、附件、标签与库配置，再重新导入、重建索引并更新业务系统中的 ID 映射。
3. 执行数据库迁移，先升级 Worker 再开放写入。启用原件替换至少需要 PostgreSQL 迁移 `000141` 或 SQLite 迁移 `000056`。切换前核对原件下载、一致性报告、检索命中与 Wiki 链接。

<a id="contributing"></a>

## 开发与贡献

| 路径 | 内容 |
| --- | --- |
| [`cmd/server/`](cmd/server/) | 服务入口、租户和服务 Key 管理命令 |
| [`internal/router/`](internal/router/) · [`internal/handler/`](internal/handler/) | HTTP 路由、访问控制和请求处理 |
| [`internal/application/`](internal/application/) | 业务逻辑、后台任务和数据访问 |
| [`internal/knowledgetools/`](internal/knowledgetools/) | Agent 可调用的知识工具 |
| [`docreader/`](docreader/) | Python 文档解析服务 |
| [`config/`](config/) · [`migrations/`](migrations/) | 配置模板和数据库迁移 |
| [`docker/`](docker/) · [`helm/`](helm/) | 镜像构建与集群部署 |

本地构建 Go 服务需要 [Go 1.26](go.mod)、CGO、C/C++ 工具链和 SQLite 开发头文件。常用命令见 [Makefile](Makefile)：

```bash
make build          # 生成 ./knowledge-base-core
make test           # 运行 Go 测试
make docker-stop    # 停止默认 Compose 服务，保留数据卷
```

提交 Pull Request 时请说明使用场景、改动范围和验证结果。涉及 API、配置或数据迁移时，请同步更新示例和升级说明。安全问题请按 [SECURITY.md](SECURITY.md) 私下报告。

## 来源与许可

本项目基于 [Tencent/WeKnora](https://github.com/Tencent/WeKnora/tree/2936e44049cb63671a4c3d561b6338b991efe53f) 开发，保留上游版权声明。项目采用 [MIT 许可证](LICENSE)，第三方组件遵循各自的许可条款，详见 [第三方声明](THIRD_PARTY_NOTICES.md) 和 [许可证目录](licenses/)。
