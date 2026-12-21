# 独立知识库：离线安装与运维手册

现场人员请看[离线安装步骤](INSTALL.md)。本手册供技术人员准备 Linux 主机、核对离线包、配置接口和管理数据使用。YHSJ 一体化安装自带知识库并自动初始化，请勿在内置实例上重复创建租户。

| 任务 | 从这里开始 |
|---|---|
| 安装前 | [准备服务器](#host) · [核对离线包](#offline) |
| 启动前 | [核对配置](#env) · [检查本地镜像](#images) · [同机 TEI](#tei) |
| 接入业务系统 | [创建租户、模型和验收](#init) · [接入 YHSJ](#yhsj) · [接口速查](README.md#接口速查) |
| 维护数据 | [备份与恢复](#backup) · [存储升级](README.md#存储升级) · [问题定位](#help) |

<a id="host"></a>
## 1. 主机、网络与数据

使用 Linux x86-64、Bash 和 Docker Compose 单机部署。准备 Docker Engine 和支持 `up --wait --wait-timeout`、`--no-build`、`--pull never` 的 Compose 插件。所有步骤用有 Docker 权限的专用运维账号执行。

**Ubuntu Server 24.04 LTS 标准版（amd64）**：打开交付目录的 `04-Ubuntu-24.04-amd64/安装说明.html`，将同目录的 `docker-tools.tar` 和 `docker-tools.tar.sha256` 放到 `/mnt/delivery`，按说明校验并解压。

- 已有 Docker 或不确定：用部署账号执行 `check`。通过就跳过安装。服务或权限异常请原管理员处理。
- 全新服务器、没有业务和容器软件：用 `install` 安装 Docker 和工具，核准专用账号后重新登录。
- Docker 和 Compose 正常，只缺工具：在维护时段用 `tools` 补工具，随后用部署账号执行 `check`。

其他系统需使用匹配的离线依赖包。用实际部署账号核对：

```bash
docker info
docker compose version
command -v bash curl jq openssl tar gzip sha256sum od sed grep find diff unzip
uname -m
df -h
```

确认架构为 `x86_64`、工具齐全。准备容器数据盘、镜像导入空间、模型目录、原件与索引增长空间及独立备份盘。

| 默认服务 | 容器内地址 | 宿主机入口或持久卷 |
|---|---|---|
| `app` | `app:8080` | 默认 `127.0.0.1:8080`，提供 HTTP API 和后台任务处理 |
| `docreader` | `docreader:50051` | gRPC 仅容器间使用；`docreader-tmp` 与 App 共享临时图片 |
| `postgres` | `postgres:5432` | `postgres-data`，保存租户、模型、元数据、文档分块等 |
| `redis` | `redis:6379` | `redis-data`，任务队列 |
| `qdrant` | `qdrant:6334` | `qdrant_data`，默认回环端口 6333 / 6334 |
| `minio` | `minio:9000` | `minio_data`，默认回环端口 9000 / 9001 |

只向授权业务后端提供 App 入口。跨主机时优先由同机 HTTPS 代理转发至 `127.0.0.1:8080`；直接绑定内网 IP 时限源访问。Compose 固定了 `KB-Core-*` 容器名，多套独立部署请使用隔离主机。保持部署目录名称和 Compose 项目名稳定，以免连接到另一套卷。

<a id="offline"></a>
## 2. 核对离线包

确认校验值来自可信渠道，把 `02-Core` 下对应的文件直接放在 `/mnt/delivery/`。向安装人员说明检索方式、模型服务负责人和安装目录。

| 用途 | 文件 |
|---|---|
| 独立知识库，必备 | `kb-core-offline.tar` 和 `kb-core-offline.tar.sha256` |
| 可选：在同一台机器运行向量和重排模型 | `core-tei.tar` 和 `core-tei.tar.sha256` |

按[安装指南第 2～4 步](INSTALL.md#offline)核对、解压、导入知识库镜像并生成密码。解包目录应保留 `core-images.tar.gz`、`docker-compose.yml`、隐藏文件 `.env.example`、`config/config.yaml` 和 `images.txt`。缺少文件请重新领取完整安装包。对话模型、独立 OCR 服务和 ODL 混合模式所需的额外服务均需另行准备。

<a id="env"></a>
## 3. 核对配置

下文命令均从解压得到的 `kb-core-offline` 目录执行。首次安装按[自动生成系统密码](INSTALL.md#env)创建 `.env`。已有环境从备份恢复原 `.env`，不要重新生成。保持权限 `0600`，不要在共享终端打开命令跟踪或输出完整配置。启动前核对：

- `SYSTEM_AES_KEY` 的值必须恰好 32 字节。`openssl rand -hex 16` 产生 32 个 ASCII 字符。保留原密钥，丢失会影响持久化凭据的读取。可选 `SYSTEM_SIGNING_KEY` 如有设置，也要随备份保管。
- `DB_PASSWORD`、`REDIS_PASSWORD`、`MINIO_ACCESS_KEY_ID`、`MINIO_SECRET_ACCESS_KEY` 应为本部署专用值。模板中的 `minioadmin` 不能直接投产。确认 `MINIO_ENDPOINT=minio:9000`、`MINIO_BUCKET_NAME=knowledge` 后再建租户。
- 默认 `DB_DRIVER=postgres`、`RETRIEVE_DRIVER=qdrant`、`STORAGE_TYPE=minio`、`AUTO_MIGRATE=true`。使用随附服务时保留容器地址，不能把数据库和存储地址改成宿主机的 `localhost`。
- `KB_CORE_VERSION` 对应两个应用镜像的标签，须与包内 `images.txt` 一致。修改 `APP_BIND` 或 `APP_PORT` 后相应调整后文的 `CORE_URL`。确认 `config/config.yaml` 是可读的普通文件。
- 使用内网模型时，按最小范围设置 `SSRF_WHITELIST`，例如 `SSRF_WHITELIST=embedding.intra.example,rerank.intra.example`。仅写主机名或 IP；`SSRF_WHITELIST_EXTRA` 的 Compose 默认值保留 `qdrant,minio`。严格隔离可用 `SSRF_DNS_WHITELIST_ONLY=true`，开启前列出所有必要模型、回调和出站目标。网络出口仍由防火墙控制。
- `app` 会读取 `.env`；DocReader 仅接收 Compose 显式映射的参数。可选的 `config/builtin_models.yaml` 和 `config/models.json` 属于现场配置。需要时从 `.example` 复制并填写，在 `docker-compose.yml` 的 `app.volumes` 下取消对应挂载行的注释。内置模型会面向所有租户，单租户配置优先用第 6 节的 API。

<a id="images"></a>
## 4. 检查本地镜像

`images.txt` 应列出 `knowledge-base-core/app`、`knowledge-base-core/docreader`、`paradedb/paradedb`、`redis`、`pgsty/minio`、`qdrant/qdrant` 六种镜像。同机 TEI 的镜像在配套包内，稍后单独导入。

```bash
docker compose config --quiet
docker compose config --images | sort -u | diff -u images.txt -
while IFS= read -r image; do
  docker image inspect --format '{{.Os}}/{{.Architecture}} {{.Id}}' "$image"
done < images.txt
```

清单对比应无差异，六个镜像都应存在且架构与主机匹配。缺失时先核对版本，再从 `core-images.tar.gz` 重新导入。确认无误后按[安装指南第 5 步](INSTALL.md#run-offline)启动。

标准 App 镜像已包含 DuckDB 扩展。保留默认加载设置，`DUCKDB_SKIP_EXTENSION_LOAD=1` 会跳过加载，可能导致 Excel 入库失败。需要处理表格时请在内网验证实际工作簿。

<a id="tei"></a>
## 5. 可选：给独立知识库配同机 TEI

已有向量服务时跳过本节。以下方式让 App 通过内部网络访问两个模型，无需发布推理端口。两套权重和分词器约 4.58 GB，每个容器默认 CPU 上限 4、内存上限 6 GiB。

### 5.1 核对同机 TEI 文件

按[同机安装 TEI](INSTALL.md#tei)的第一段命令将 `core-tei.tar` 解压到知识库目录，校验文件并导入镜像。确认 `tei-image.txt` 的镜像类型与交付清单一致。`tei/embedding/` 是 `BAAI/bge-m3`，`tei/reranker/` 是 `BAAI/bge-reranker-v2-m3`，保留全部子目录。

随包的 `compose.core.tei.yml` 已将 App 接入两个模型的内部网络，并把 `tei-embedding`、`tei-reranker` 加入额外白名单。请保留该文件，不要替换成公司端或独立 TEI 的配置。使用 CPU 包时继续执行安装指南的启动和检查命令。

<a id="gpu"></a>
### 5.2 GPU 和后续启停

**只有另行领取 GPU 离线包时才启用 GPU。** 先核对驱动、NVIDIA Container Toolkit 和镜像是否匹配目标卡型。在 `.env` 中把 `YHSJ_TEI_GPU_IMAGE` 设为该包 `tei-image.txt` 中的完整镜像名和标签。启动及维护时，在 `-f compose.core.tei.yml` 后追加 `-f compose.tei.gpu.yml`。CPU 包保持原命令。

同机 TEI 的完整组合如下。GPU 去掉第二行开头的 `#`。整套服务的 `up`、`stop`、`down` 都使用同一组合；新终端先重新执行。

```bash
dc=(docker compose -f docker-compose.yml -f compose.tei.yml -f compose.core.tei.yml)
# dc+=(-f compose.tei.gpu.yml)
"${dc[@]}" config --quiet
```

<a id="init"></a>
## 6. 初始化、入库与模型验收

### 6.1 检查依赖

```bash
CORE_URL=http://127.0.0.1:8080
docker compose ps
curl -fsS "$CORE_URL/health"
curl -fsS "$CORE_URL/ready"
docker compose logs --tail=60 app docreader
```

`/health` 表示 App 存活。`/ready` 返回 200 时，数据库、MinIO、Qdrant、已配置的 Redis 和 DocReader 才就绪。依赖失败返回 503，模型可用性需要再做实际入库和检索。

### 6.2 创建租户和模型

以下例子在同一 Bash 终端执行。先定义 `corectl` 并查已有租户。签发后立即将必要凭据放入受控的密钥管理系统，避免记录命令输出或调试日志。Core Key 仅交给业务后端。

```bash
set -o pipefail
corectl() { docker compose exec -T app knowledge-base-core "$@"; }
corectl tenant-list
```

若用于 YHSJ 外置服务，直接看[接入 YHSJ](#yhsj)。仅当需要创建新的独立业务空间时执行下方命令。已有租户应复用正确的租户 ID 和服务凭据，避免重复创建。

```bash
TENANT_ID=$(corectl tenant-create --name knowledge-workspace | jq -er '.id')
MODEL_KEY=$(corectl key-create --tenant "$TENANT_ID" --name model-admin \
  --capabilities manage_models | jq -er '.token')
KB_ADMIN_KEY=$(corectl key-create --tenant "$TENANT_ID" --name kb-admin \
  --capabilities manage_kbs | jq -er '.token')
```

使用第 5 节的内置网络时设置：

```bash
EMBEDDING_URL=http://tei-embedding:80/v1
EMBEDDING_MODEL=BAAI/bge-m3
EMBEDDING_DIM=1024
EMBEDDING_API_KEY=''
```

外部服务请将以上四项换成 App 可访问的实际 OpenAI 兼容地址、模型、维度和密钥。接着执行 [README 初始化第 2、3 步](README.md#first-model)的代码块，创建向量模型、文档库和限定该库的 `INGEST_KEY`、`RETRIEVE_KEY`。保留 `MODEL_ID`、`KB_ID` 和上述变量。按[入库与检索](README.md#入库与检索)上传示例文档、等待 `parse_status=completed`、核查命中内容及文档 ID。不要在租户间复用 Key。

### 6.3 可选：实测 TEI 重排

需要先完成上一节入库。示例仅适用于配套 TEI，外部服务按实际地址与认证修改。重排的 `base_url` 使用服务根地址。

```bash
RERANK_ID=$(
  curl -fsS "$CORE_URL/api/v1/models" -H "X-API-Key: $MODEL_KEY" \
    -H 'Content-Type: application/json' --data-binary @- <<'JSON' | jq -er '.data.id'
{
  "name":"BAAI/bge-reranker-v2-m3","type":"Rerank","source":"remote",
  "parameters":{"provider":"huggingface_tei","base_url":"http://tei-reranker:80","api_key":""}
}
JSON
)
jq -n --arg kb "$KB_ID" --arg model "$RERANK_ID" '{
  query:"设备多久巡检一次？", knowledge_base_ids:[$kb],
  rerank:{enabled:true,model_id:$model}
}' | curl -fsS "$CORE_URL/api/v1/knowledge-search" \
  -H "X-API-Key: $RETRIEVE_KEY" -H 'Content-Type: application/json' \
  --data-binary @- | jq '{results:.data, rerank:.meta.rerank}'
```

核对命中来源，查看 `rerank.applied` 和 `rerank.outcome`。`model_error`、`model_unavailable` 或 `no_model` 可能仍返回原召回结果。若无候选，先用关闭重排的查询核对索引。TEI 不提供生成式对话；摘要、问题生成和自动 Wiki 另需配置可用模型。

<a id="yhsj"></a>
### 6.4 外置 Core 接入 YHSJ

先执行第 6.2 节的第一段命令，定义 `corectl` 和核对租户归属。仅在全新公司需要专用租户时执行 `TENANT_ID=$(corectl tenant-create --name yhsj | jq -er '.id')`。按 YHSJ 运维手册“外置 Core”分能力签发 8 组 Key。确认公司服务、模型和回调地址均可从各自的容器访问。检查公司侧 `/api/yhsj/v1/health/knowledge` 并执行实际入库、检索和原件下载。无需为同一租户重复运行示例建库。

<a id="backup"></a>
## 7. 备份、恢复与问题定位

**备份范围**：原 `.env`、配置及自定义挂载、同版本离线包和校验文件、镜像清单、PostgreSQL、MinIO、Qdrant、Redis。模型权重和外部系统由各部署另外备份。保留安装包不能代替业务卷备份。

下面是默认六服务的停机冷备示例。先阻止写入，等待队列排空，停止全部服务。利用现有 `postgres` 镜像里的 `tar` 备份干净关闭的卷，恢复时必须使用相同镜像版本和架构。`docreader-tmp` 是临时目录。若使用同机 TEI，另备并恢复第 5 节的配置、脚本、模型、控制状态和镜像，停机和重启应使用[完整组合](#gpu)。

**备份和恢复都要先定义下面的函数**。它根据 Compose 服务和实际挂载路径选取数据卷。使用自定义挂载时先核对路径；以下只适用于默认命名卷。

```bash
data_volume() {
  local id target
  case "$1" in
    postgres) target=/var/lib/postgresql/data ;;
    redis|minio) target=/data ;;
    qdrant) target=/qdrant/storage ;;
    *) return 1 ;;
  esac
  id=$(docker compose ps -aq "$1") || return 1
  docker inspect "$id" | jq -er --arg dst "$target" \
    '.[0].Mounts[] | select(.Type == "volume" and .Destination == $dst) | .Name'
}
```

**备份**：在部署目录执行。

```bash
set -euo pipefail
umask 077
backup="$HOME/kb-backup-$(date +%Y%m%d-%H%M%S)"
mkdir "$backup"
docker compose stop
docker compose ps -a
```

确认各数据服务已正常退出。下面的 `docker compose ps -aq` 需要原容器仍在，因此备份前不要 `down`。

```bash
cp .env docker-compose.yml "$backup/"
cp -R config "$backup/"
docker compose config --images | sort -u > "$backup/images.txt"
for svc in postgres redis minio qdrant; do
  volume=$(data_volume "$svc")
  docker volume inspect "$volume" >/dev/null
  docker run --rm --pull never --network none --user 0 \
    --mount "type=volume,src=$volume,dst=/snapshot,readonly,volume-nocopy" \
    --entrypoint tar paradedb/paradedb:v0.25.11-pg17 \
    -C /snapshot -cf - . | gzip -1 > "$backup/$svc.tar.gz"
  gzip -t "$backup/$svc.tar.gz"
done
(
  cd "$backup"
  find . -type f ! -name SHA256SUMS -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS
  sha256sum -c SHA256SUMS
)
docker compose up -d --no-build --pull never --wait --wait-timeout 300
```

将备份加密并异机保管。**只在全新隔离主机恢复**：导入原镜像，进入空的部署目录，重新定义本节的 `data_volume` 函数。核对归档来源与摘要后放回配置，恢复原自定义挂载，再创建空容器和卷。禁止向已有生产卷解压。

```bash
set -euo pipefail
backup=/secure/实际备份目录
(cd "$backup" && sha256sum -c SHA256SUMS)
cp "$backup"/{.env,docker-compose.yml} .
cp -R "$backup/config" .
chmod 600 .env
docker compose create --no-build --pull never
for svc in postgres redis minio qdrant; do
  volume=$(data_volume "$svc")
  docker volume inspect "$volume" >/dev/null
  gzip -dc "$backup/$svc.tar.gz" | docker run --rm -i --pull never --network none \
    --user 0 --mount "type=volume,src=$volume,dst=/snapshot,volume-nocopy" \
    --entrypoint sh paradedb/paradedb:v0.25.11-pg17 -ec '
      cd /snapshot
      contents=$(ls -A)
      [ -z "$contents" ] || { echo "目标卷非空，已停止恢复" >&2; exit 1; }
      exec tar -xf -
    '
done
docker compose up -d --no-build --pull never --wait --wait-timeout 300
```

核对 `/ready`、`tenant-list`、原件下载、检索和 `GET /api/v1/knowledge-bases/:id/consistency`，确认后再切换调用方。版本升级先备份并保留旧镜像；数据库迁移后回退使用升级前的配套快照。

<a id="help"></a>
### 问题定位

| 症状 | 建议排查 |
|---|---|
| 启动提示配置不存在或挂载成目录 | 确认当前目录有 `.env`、`config/config.yaml`，检查文件权限和实际挂载路径 |
| `pull never` 仍提示缺镜像 | 检查版本、架构、profile 和 `images.txt`，补齐归档后重新 `docker load` |
| `/health` 成功、`/ready` 失败 | `docker compose ps -a`，查看 `app`、`docreader` 和对应数据服务日志，核对账号、容器地址与白名单 |
| Key 创建失败、请求 401 或 403 | 检查主密钥长度、租户、Key 能力、库范围和到期时间；用 `key-list` 查询元数据 |
| 入库停滞、检索无结果 | 查 `GET /api/v1/knowledge/:id/stages`，核对 Redis、解析器、模型维度和 Qdrant；对大文件检查上传上限和超时 |
| 内网模型不通 | 从 App 网络确认域名、TLS 信任、端口和出站白名单。外部模型根地址不能写成 App 的 `127.0.0.1` |
