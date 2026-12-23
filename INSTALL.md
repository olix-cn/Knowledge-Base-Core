# 独立知识库离线安装指南

本指南适用于在 Linux x86-64 服务器上首次离线部署 Knowledge Base Core。安装后可通过 HTTP API 完成文档入库和检索，服务本身不提供登录页面。

将下列离线包和校验文件放在服务器的 `/mnt/delivery` 目录中。安装过程无需访问外网。

| 用途 | 需要的文件 |
|---|---|
| 安装独立知识库，必备 | `kb-core-offline.tar` 和 `kb-core-offline.tar.sha256` |
| 在这台服务器上[同时安装检索服务 TEI](#tei) | 还需 `core-tei.tar` 和 `core-tei.tar.sha256`。使用已有向量服务时可省略 |

> **只用于首次安装。** 如果这台机器装过独立知识库，或要恢复以前的资料，请先停下，交给技术人员[核对原配置和备份](OPERATIONS.md#backup)。不要删除文件、改文件夹名或重设密码。

<a id="host"></a>
## 第 1 步：确认服务器和文件

- [ ] 部署账号能登录服务器并使用 Docker。已按[服务器准备说明](OPERATIONS.md#host)核对 Docker Compose、命令行工具和磁盘空间。
- [ ] 打开 `/mnt/delivery` 能直接看到上表所需的安装包和校验文件，已向交付人员确认文件来源。
- [ ] 已确认用哪种方式查资料：**连接已有模型服务**，或**在本机安装 TEI**。TEI 负责找出相关段落并排序。生成回答或摘要还需另配对话模型。

在服务器上打开 Bash 终端，或远程登录后进入 Bash。**一直用同一个窗口，每次只复制一个框的全部命令，粘贴后按回车。** 用记事本查看时，不要复制代码框上下带反引号的行。没看到写明的成功提示就先停下，查看[常见问题](#help)。

```bash
uname -m
docker info >/dev/null && docker compose version &&
type -P bash tar gzip sha256sum od sed grep find diff curl jq openssl >/dev/null &&
echo '服务器准备好了'
```

第一行应是 `x86_64`，最后应看到 `服务器准备好了`。如果没有看到，先停下。提示没有权限时请管理员核对账号和服务，不要重装 Docker。

<a id="offline"></a>
## 第 2 步：核对并解压知识库安装包

**先检查安装包是否完整。**

```bash
cd /mnt/delivery && sha256sum -c kb-core-offline.tar.sha256 && echo '安装包核对通过'
```

看到 `安装包核对通过` 后，解压到当前账号主目录下的新文件夹。**只解压外层**，里面的 `core-images.tar.gz` 保持原样。

```bash
mkdir -m 750 "$HOME/kb-core-offline" &&
tar -xf kb-core-offline.tar --strip-components=1 -C "$HOME/kb-core-offline" &&
cd "$HOME/kb-core-offline" && sha256sum -c SHA256SUMS && echo '安装文件齐全'
```

## 第 3 步：导入知识库软件

看到 `安装文件齐全` 后，在同一窗口执行。文件较大，请等待。

```bash
docker load -i core-images.tar.gz && echo '知识库软件已导入'
```

看到 `知识库软件已导入` 再继续。

<a id="env"></a>
## 第 4 步：自动生成系统密码

**只执行一次。** 把下面整框复制到刚才的窗口，包括开头和结尾的括号。无需填写或记住这些密码。

```bash
(
  set -euo pipefail
  umask 077
  if [[ -e .env ]]; then echo '已有配置，请联系技术人员。'; exit 1; fi
  db=$(openssl rand -hex 32)
  redis=$(openssl rand -hex 32)
  minio=$(openssl rand -hex 24)
  aes=$(openssl rand -hex 16)
  sed -e "s/^DB_PASSWORD=.*/DB_PASSWORD=$db/" \
      -e "s/^REDIS_PASSWORD=.*/REDIS_PASSWORD=$redis/" \
      -e 's/^MINIO_ACCESS_KEY_ID=.*/MINIO_ACCESS_KEY_ID=kbcore/' \
      -e "s/^MINIO_SECRET_ACCESS_KEY=.*/MINIO_SECRET_ACCESS_KEY=$minio/" \
      -e "s/^SYSTEM_AES_KEY=.*/SYSTEM_AES_KEY=$aes/" .env.example > .env
  docker compose config --quiet
  echo '初始配置已保存'
)
```

看到 `初始配置已保存` 即可。密码保存在安装目录的隐藏文件 `.env` 中，请随数据一起加密备份。**仅限授权运维人员读取，切勿截图或转发。**

<a id="run-offline"></a>
## 第 5 步：启动知识库（只选一项）

已有可用的向量服务时，选「已有服务」。使用 `core-tei.tar` 在本机运行模型时，直接看[同机安装 TEI](#tei)。

### 已有服务：连接内网模型

请技术人员先[登记允许连接的内网地址](OPERATIONS.md#env)。然后执行：

```bash
docker compose up -d --no-build --pull never --wait --wait-timeout 300 && echo '知识库启动完成'
```

看到 `知识库启动完成`，直接去[第 6 步](#init)。

<a id="tei"></a>
### 同机安装 TEI：在这台服务器上查资料

下列命令适用于 CPU 离线包。另有匹配 NVIDIA 显卡的 GPU 离线包时，请技术人员按 [GPU 说明](OPERATIONS.md#gpu)处理。

在知识库安装目录检查并导入 `core-tei.tar`。包内已包含向量模型、重排模型和配套配置，无需另行复制模型文件。

```bash
(cd /mnt/delivery && sha256sum -c core-tei.tar.sha256) &&
tar -xf /mnt/delivery/core-tei.tar && sha256sum -c TEI-SHA256SUMS &&
bash prepare-tei.sh --offline && docker load -i tei-images.tar.gz && echo '检索文件齐全'
```

**看到 `检索文件齐全` 后，启动知识库和两个检索服务：**

```bash
docker compose -f docker-compose.yml -f compose.tei.yml -f compose.core.tei.yml \
  up -d --no-build --pull never --wait --wait-timeout 300 && echo '知识库和 TEI 启动完成'
```

看到 `知识库和 TEI 启动完成` 后，检查两个检索服务：

```bash
docker compose exec -T app curl -sS -o /dev/null -w '向量服务：%{http_code}\n' http://tei-embedding:80/health
docker compose exec -T app curl -sS -o /dev/null -w '重排服务：%{http_code}\n' http://tei-reranker:80/health
```

两行都显示 `200` 再继续。

<a id="init"></a>
## 第 6 步：确认服务就绪并验证检索

在原来的服务器窗口执行：

```bash
curl -sS -o /dev/null -w '知识库程序：%{http_code}\n' http://127.0.0.1:8080/health
curl -sS -o /dev/null -w '知识库就绪：%{http_code}\n' http://127.0.0.1:8080/ready
```

**两行都是 `200`，表示程序和配套服务已启动。** 接下来可以直接用 Core API 验证模型、入库和检索。

1. 按[初始化与模型验收](OPERATIONS.md#init)配置租户、向量模型、知识库和服务 Key，并完成手册中的[入库与检索示例](README.md#入库与检索)。
2. 核对 `设备多久巡检一次？` 的检索结果，确认命中内容包含“每七天”，文件名为 `sample.md`。
3. 如需从其他主机接入，请按[网络说明](OPERATIONS.md#host)配置访问地址。`127.0.0.1` 仅供本机访问。

<a id="help"></a>
## 常见问题

| 看到的情况 | 处理办法 |
|---|---|
| `No such file` 或 `FAILED` | 核对安装包和校验文件是否放在一起。校验失败时重新领取完整文件 |
| `File exists` 或「已有配置」 | 可能已经装过，停止操作，让技术人员核对原目录和数据 |
| `permission denied`、`command not found` | 请技术人员检查登录账号的权限和服务器工具 |
| 启动超时、出现 `000` 或 `503` | 稍等后只重做检查。仍未通过时请技术人员[查看服务状态](OPERATIONS.md#help) |
| 两行都是 `200`，业务系统仍查不到 | 请技术人员确认模型已配置、业务系统已获授权、文档已处理完成 |

报修时说明服务器、步骤、时间和报错内容。截图请遮住账号、密码、密钥和业务资料。

**技术人员入口：** [核对离线包](OPERATIONS.md#offline) · [同机 TEI 配置](OPERATIONS.md#tei) · [初始化和检索](OPERATIONS.md#init) · [备份与恢复](OPERATIONS.md#backup)
