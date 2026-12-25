# GitHub Actions 发布与部署

[CI](../.github/workflows/ci.yml) 完成测试、镜像构建和发布，再调用 [CD](../.github/workflows/cd.yml)。应用镜像统一存放在 GHCR。PostgreSQL 沿用 Compose 的官方 postgres:17 镜像。

| 事件 | 测试与构建 | 发布 GHCR | 部署 |
|---|---|---|---|
| Pull request、master 或 debug 推送 | 是 | 否 | 否 |
| main 推送或在 main 手动运行 CI | 是 | 是 | 配置仓库变量 DEPLOY_HOST 后启用 |
| 其他分支手动运行 CI | 是 | 否 | 否 |

CI 使用 PostgreSQL 17 运行集成测试、Go 竞态检测和静态检查。容器测试使用独立项目及测试凭证，不启用上游采购。生产部署与 CI 发布按仓库串行执行。可在 GitHub 的 production 环境配置审批。

## 镜像

| 镜像 | 用途 |
|---|---|
| ghcr.io/skywalker-star/digitaldistributor | 采购 API 及后台轮询 |
| ghcr.io/skywalker-star/digitaldistributor-xianyu | 可选闲鱼兼容服务 |
| ghcr.io/skywalker-star/digitaldistributor-review | 手动核查工具，不作为常驻服务启动 |

镜像路径自动使用小写仓库全名。每次发布写入 sha-完整提交号 和 latest。CD 使用发布步骤输出的 sha256 摘要。摘要也写入 GitHub Actions 运行摘要。CI 使用 GITHUB_TOKEN 写入包，CD 使用当前任务的只读 GITHUB_TOKEN。无需另外配置仓库密码。若同名包由其他仓库创建，需在包设置中为本仓库授予相应 Actions 访问权。

## GitHub 配置

在 Settings → Secrets and variables → Actions 设置。建议最后再配置 DEPLOY_HOST。该变量需设为仓库级，调用 CD 前会读取它。

| Variables | 含义 |
|---|---|
| DEPLOY_HOST、DEPLOY_USER、DEPLOY_PORT | Linux 主机名、SSH 用户和端口，端口默认 22 |
| DEPLOY_COMPOSE_FILE | 目标机 Compose 绝对路径，例如 /opt/digitaldistributor/deploy/compose.yaml |
| DEPLOY_ENV_FILE | 建议明确填 /opt/digitaldistributor/.env，默认取 Compose 同目录的 .env |
| DEPLOY_XIANYU_ENABLED | 默认 false，仅更新 API。true 同时更新闲鱼。改回 false 不会停止已有闲鱼容器，如需停用须单独执行 compose stop xianyu |
| BASTION_HOST、BASTION_USER、BASTION_PORT | 留空 BASTION_HOST 时直连，配置后使用 ProxyJump，端口默认 22 |

| Secrets | 含义 |
|---|---|
| DEPLOY_SSH_PRIVATE_KEY | 目标机部署账号对应的 SSH 私钥全文 |
| DEPLOY_SSH_KNOWN_HOSTS | 经独立核对的目标机主机公钥记录 |
| BASTION_SSH_PRIVATE_KEY、BASTION_SSH_KNOWN_HOSTS | 启用堡垒机时配置对应的私钥与主机公钥记录 |

非默认 SSH 端口使用 [host]:port 的 known_hosts 格式。私钥必须可供非交互任务使用。目标机需安装 Bash、curl、Docker Engine 和支持 --wait 的 Compose v2。Docker 守护进程需要访问 GHCR。部署用户需要 Docker 权限。

## 首次部署

1. 将 [Compose 文件](../deploy/compose.yaml) 放在服务器，按[运行手册](运行手册.md)准备 .env。CD 不上传这些文件，不改动采购开关和密钥。已有部署保留原 Compose 项目名和卷名，避免连到新数据库。新部署可在 .env 中设置 COMPOSE_PROJECT_NAME=digitaldistributor。
2. 仅启动数据库。示例在服务器的 /opt/digitaldistributor 下执行。闲鱼服务需要预先配置独立的 XY_DATABASE_URL 和调用方密钥。

   ```bash
   docker compose --env-file .env -f deploy/compose.yaml up -d --wait postgres
   ```
3. 首次运行建议保持 PURCHASE_ENABLED=false。配置 DEPLOY_HOST，选择 Actions → CI → Run workflow → main。
4. CD 先验证 Compose 镜像变量和数据库，再临时登录 GHCR，拉取所有选中镜像后执行 up --no-build --no-deps。核心服务启动时进行数据库迁移。CD 不重建数据库、不删除生产卷。
5. API 和闲鱼分别通过主机回环端口 3000 和 3001 的 GET /health/ready 检查。204 表示本进程能访问数据库，503 表示不可用。它不会购买商品，也不保证闲鱼发货或上游可用性。启用采购时，启动账户校验或首次对账失败也会使 API 探针失败。

## 更新与回退

- Compose 或 .env 配置变化需要先同步服务器文件。脚本在部署前校验 DD_API_IMAGE 和可选的 DD_XIANYU_IMAGE 是否解析为本次发布的摘要。
- 拉取失败时不会替换正在运行的服务。启动或就绪检查失败会令 CD 失败，不自动回退数据库。
- 需回退时，从上一次成功运行摘要复制镜像完整引用到服务器环境变量 DD_API_IMAGE 和 DD_XIANYU_IMAGE，先确认数据库兼容性，再使用有包读取权限的 Docker 会话执行下列命令。仅启用 API 时删去 --profile xianyu 和末尾的 xianyu。

  ```bash
  docker compose --env-file .env -f deploy/compose.yaml --profile xianyu up -d --no-build --no-deps --pull always --wait api xianyu
  ```
