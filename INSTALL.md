# 独立知识库离线安装指南

**正在安装 YHSJ 公司系统？** 公司安装包已经包含知识库。请回到公司包里的 `INSTALL.md`，不用执行下面的命令。

只有交付人员明确要求**单独装一套知识库**时，才使用本指南。装好后由业务系统连接它。服务器上没有给员工登录的网页。

把 `02-Core` 里的下列文件放在服务器的 `/mnt/delivery` 文件夹中。安装期间保留公司内网连接，无需访问外网。

| 用途 | 需要的文件 |
|---|---|
| 安装独立知识库，必备 | `kb-core-offline.tar` 和 `kb-core-offline.tar.sha256` |
| 在这台服务器上[同时安装检索服务 TEI](#tei) | 还要带上 `core-tei.tar` 和 `core-tei.tar.sha256`。使用公司已有服务时可省略 |

> **只用于首次安装。** 如果这台机器装过独立知识库，或要恢复以前的资料，请先停下，交给技术人员[核对原配置和备份](OPERATIONS.md#backup)。不要删除文件、改文件夹名或重设密码。

<a id="host"></a>
## 第 1 步：确认服务器和文件

**先看服务器。** 全新 Ubuntu Server 24.04 标准版（x64），请管理员先打开 `04-Ubuntu-24.04-amd64/安装说明.html`，按「新机安装」操作。已有 Docker 的先检查，只缺工具时选「只补工具」。看到 `服务器准备好了` 后回到这里。其他系统请管理员准备匹配的离线包。

- [ ] 能用管理员核准的部署账号登录 Linux 服务器，磁盘空间足够。管理员已按[服务器准备说明](OPERATIONS.md#host)确认所需工具齐全。
- [ ] 打开 `/mnt/delivery` 能直接看到上表所需的安装包和校验文件，已向交付人员确认文件来源。
- [ ] 已确认用哪种方式查资料：**连接已有模型服务**，或**在本机安装 TEI**。TEI 负责找出相关段落并排序。生成回答或摘要还需另配对话模型。

在服务器上打开「终端」，或通过公司提供的远程终端登录。请技术人员确认窗口使用 Bash。**一直用同一个窗口，每次只复制一个框的全部命令，粘贴后按回车。** 用记事本查看时，不要复制代码框上下带反引号的行。没看到写明的成功提示就先停下，查看[常见问题](#help)。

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

看到 `初始配置已保存` 即可。密码保存在安装文件夹中的隐藏文件 `.env`，请让技术人员随数据一起备份。**不要打开截图、发到群里或交给员工。**

<a id="run-offline"></a>
## 第 5 步：启动知识库（只选一项）

公司提供了内网模型服务地址的，选「已有服务」。拿到 `core-tei.tar` 要在本机查资料的，直接看[同机安装 TEI](#tei)。

### 已有服务：连接公司内网模型

请技术人员先[登记允许连接的内网地址](OPERATIONS.md#env)。然后执行：

```bash
docker compose up -d --no-build --pull never --wait --wait-timeout 300 && echo '知识库启动完成'
```

看到 `知识库启动完成`，直接去[第 6 步](#init)。

<a id="tei"></a>
### 同机安装 TEI：在这台服务器上查资料

下列命令适用于 CPU 离线包。另有匹配 NVIDIA 显卡的 GPU 离线包时，请技术人员按 [GPU 说明](OPERATIONS.md#gpu)处理。

继续留在知识库安装目录，检查并导入 `core-tei.tar`。包内已有两个模型和配套配置，无需复制 `BAAI` 文件夹，也不用 `03-TEI` 里的独立安装包。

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
## 第 6 步：确认启动成功，交给业务系统负责人

在原来的服务器窗口执行：

```bash
curl -sS -o /dev/null -w '知识库程序：%{http_code}\n' http://127.0.0.1:8080/health
curl -sS -o /dev/null -w '知识库就绪：%{http_code}\n' http://127.0.0.1:8080/ready
```

**两行都是 `200`，表示程序和配套服务已启动。** 还要接入业务系统并试查一份文档，才能确认用户能正常查资料。

1. 告诉技术人员安装机器、安装目录、是否带 TEI，以及上面的检查结果。`127.0.0.1` 只在这台机器上有效，不能作为其他电脑的访问地址。
2. 请技术人员完成[业务系统接入](OPERATIONS.md#init)。若专门给 YHSJ 提供外置知识库，按[接入 YHSJ](OPERATIONS.md#yhsj)操作。
3. 请业务负责人只连公司内网，上传一份写有“示例设备每七天巡检一次。”的文档，等处理完成后搜索 `设备多久巡检一次？`。确认结果里有“每七天”和正确的文件名。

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
