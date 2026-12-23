# DocReader 文档解析服务

DocReader 负责解析文档，随 Core 的默认 Compose 服务一起启动。部署步骤见 [Core 安装手册](../INSTALL.md)。

- `app` 通过 gRPC 访问 `docreader:50051`，默认仅使用容器网络，宿主机无需开放 50051 端口。
- `docreader` 和 `app` 将共享卷 `docreader-tmp` 挂载到 `/tmp/docreader`。DocReader 写入临时图片，`app` 只读。
- Core 负责持久化原件与附件，默认存入 `minio`。

## 配置

在 Core 部署目录中编辑 [`.env`](../INSTALL.md#env)。DocReader 仅接收 [docker-compose.yml](../docker-compose.yml) 中 `docreader.environment` 显式映射的变量。

| 配置 | Compose 默认值与用途 |
|---|---|
| `DOCREADER_ADDR`、`DOCREADER_TRANSPORT` | Core 客户端地址 `docreader:50051`、协议 `grpc`。调整端口须同步服务端和探针。 |
| `DOCREADER_GRPC_PORT`、`DOCREADER_GRPC_MAX_WORKERS` | 服务端口 50051、并发工作线程 4。 |
| `MAX_FILE_SIZE_MB`、`DOCREADER_GRPC_MAX_FILE_SIZE_MB` | 上传默认 50 MB，RPC 上限默认跟随上传上限。大文档还需检查网关、内存和超时。 |
| `KB_CORE_DOCUMENT_PROCESS_TIMEOUT`、`KB_CORE_DOCREADER_CALL_TIMEOUT` | 整体处理和单次 RPC 超时，后者应短于前者。 |
| `DOCREADER_MARKITDOWN_MAX_WORKERS`、`DOCREADER_ODL_MAX_WORKERS` | 各默认 1；OpenDataLoader 转换还消耗 JVM 资源。 |
| `DOCREADER_DOCX_MAX_PAGES`、`DOCREADER_HTML_MAIN_CONTENT` | DOCX 页数限制默认 0；HTML 默认整页处理，启用后优先提取正文。 |
| `DOCREADER_PDF_RENDER_MAX_WORKERS`、`DOCREADER_PDF_RENDER_PARALLELISM` | 默认同时渲染 1 份，单份按 CPU 并行、上限 4。内存紧张时先降为 1。 |
| `DOCREADER_PDF_RENDER_DPI`、`DOCREADER_PDF_JPEG_QUALITY`、`DOCREADER_PDF_RENDER_MAX_EDGE` | 默认 200 DPI、质量 85、最长边 2000 像素。 |
| `DOCREADER_XLSX_PERCENT_AS_TEXT`、`DOCREADER_XLSX_PCT_ROW_HINT_MIN` | 默认 `false`、`0`。可把百分比按显示文本输出；改变数值类型前先核对下游分析要求。 |
| `DOCREADER_ODL_HYBRID`、`DOCREADER_ODL_HYBRID_URL` | 默认 `off`；启用前另备 `odl-hybrid` 镜像和模型，容器地址 `http://odl-hybrid:5002`。 |
| `DOCREADER_EXTERNAL_HTTP_PROXY`、`DOCREADER_EXTERNAL_HTTPS_PROXY` | 网页和远程图片读取使用。隔离网按实际出口配置，并核对出站白名单。 |
| `GRPC_TLS_ENABLED`、`GRPC_TLS_CA`、`GRPC_TLS_CERT`、`GRPC_TLS_KEY`、`GRPC_AUTH_TOKEN` | 跨主机时须同时配置两端、挂载证书并相应调整健康探针。 |

## 运维检查

在 Core 部署根目录运行：

```bash
docker compose ps docreader
docker compose logs --tail=100 docreader app
docker compose exec -T docreader grpc_health_probe -addr=127.0.0.1:50051
curl -fsS http://127.0.0.1:8080/ready
```

健康探针通过后，再用实际需要的 PDF、DOCX 或表格验证分块和原件下载。若只有某类文档失败，结合 `GET /api/v1/knowledge/:id/stages` 和同一时段日志核对解析引擎、超时、临时卷及额外模型依赖。离线环境无法直接抓取公网 URL。
