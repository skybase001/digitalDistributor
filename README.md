# digitalDistributor

独立的数字商品采购 REST 服务。Go 1.25+、Gin、pgx、PostgreSQL 17，金额使用 shopspring/decimal。闲鱼接入层独立于服务。

## 当前范围

[运行环境变量配置指南](docs/环境变量配置.md) 包含只读试跑、生产采购、闲鱼接入和核查工具的配置示例。

[GitHub Actions CI/CD](docs/CI-CD.md) 包含 GHCR 发布、SSH 直连或堡垒机部署、就绪检查与回退说明。

已实现 8 个核心路由、独立闲鱼兼容服务、调用方权限、采购防重、后台恢复、资金占款和加密交付。默认停购。本地验证使用隔离 PostgreSQL 17 和模拟采购。

[运行手册](docs/运行手册.md) · [OpenAPI 3.1](docs/openapi.json) · [G2Bulk 适配器](internal/supplier/g2bulk/README.md)

## 离线模拟闲鱼采购

在仓库根目录用 Bash 执行。首次生成独立凭证，已有 .env.mock 时跳过第一行。保留该文件以便重启后解密旧卡。模拟项目使用独立卷、镜像标签和本机端口 13000、13001、15432。

```bash
python3 deploy/scripts/mock-env.py
set -a
source .env.mock
set +a
docker compose -p dd-mock --env-file .env.mock -f deploy/compose.yaml --profile xianyu up -d --build
curl -i http://127.0.0.1:13001/health/ready
```

两个服务的 /health/ready 均返回 204 后，在同一终端下单。重复执行 curl 可验证同单返回相同的 MOCK-CARD 虚拟卡。切换商品时换一个订单号。

```bash
item=mock_success
order="test-$(date +%s)-$item"
curl -sS http://127.0.0.1:13001/api/v1/xianyu/cards \
  -H "Authorization: Bearer $XY_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"shop_id\":\"mock-account\",\"buyer_id\":\"buyer1\",\"order_id\":\"$order\",\"item_id\":\"$item\",\"quantity\":\"1\"}"
```

| item | 预期 |
|---|---|
| mock_success | 成功，返回虚拟卡 |
| mock_pending | 约 10 秒后供应商可交付，等待后台轮询后重发同一请求 |
| mock_timeout | 模拟扣款后响应丢失，后台按原订单找回，重发同一请求取卡 |
| mock_failed | 供应商拒单 |
| mock_no_stock | 库存不足 |
| mock_no_balance | 供应商下单时拒绝扣款，返回余额不足的订单错误 |

模拟商品单价 1 USD。SUPPLIER_MODE=mock 时核心服务仅访问本地模拟供应商，忽略 G2Bulk 凭证。两个进程都使用 dd_mock schema，数据库账号需有建 schema 权限。PURCHASE_ENABLED 仍控制下单。未设置模式时默认 live。闲鱼进程通过 CORE_URL 调用核心，单独配置闲鱼进程无法切换核心的供应商。使用独立终端联调，结束后关闭该终端以清除导出的变量。

```bash
docker compose -p dd-mock --env-file .env.mock -f deploy/compose.yaml --profile xianyu down
```

## Linux 本地运行

在项目根目录使用 Bash，安装 Go 后执行。应用读取进程环境变量，不会自动加载 .env。

```bash
export API_KEY="$(openssl rand -hex 32)"
export G2BULK_PUBLIC_CATALOG=true
go mod download
go test ./...
go vet ./...
go run ./cmd/server
```

另开终端并设置相同的 API_KEY 后，可用以下请求验证。未开启公开目录也未配置供应商密钥时，四个读取路由保留 501。

```bash
curl -fsS -H "Authorization: Bearer $API_KEY" 'http://127.0.0.1:3000/api/v1/products?limit=3'
G2BULK_LIVE_CATALOG_TEST=1 go test -count=1 -v ./tests/integration -run TestLivePublicCatalog
```

余额查询需要单独注入 G2BULK_API_KEY，该密钥具备采购能力。不要使用供应商密钥作为本地 API_KEY。未接入本地账本时，余额响应的 available、reserved、safety_amount 均为 null。

默认监听 127.0.0.1:3000，使用 HOST、PORT 调整。未设置 DATABASE_URL 时跳过数据库，设置后会在启动时用 pgx 检查连接。数据库不可达则退出。API_KEY 至少 32 字节，重启请使用相同密钥。API 请求头为 `Authorization: Bearer <API_KEY>`。

## 构建与部署

- `make linux` 生成静态 Linux amd64 文件 `bin/digital-distributor`。目标机器设置 API_KEY 后运行 `./bin/digital-distributor`，无需安装 Go。ARM 服务器请用 `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o bin/digital-distributor-arm64 ./cmd/server`。
- Docker Compose 本地联调可在项目根目录执行以下命令。使用十六进制密码避免连接串转义问题。首次创建卷后保留密码，配置变化不会重置旧卷密码。

```bash
export API_KEY="$(openssl rand -hex 32)"
export G2BULK_PUBLIC_CATALOG=true
export POSTGRES_PASSWORD="$(openssl rand -hex 24)"
docker compose -f deploy/compose.yaml up -d --build
curl -i -H "Authorization: Bearer $API_KEY" http://127.0.0.1:3000/api/v1/products
docker compose -f deploy/compose.yaml down
```

## 工程结构

| 目录 | 职责 |
|---|---|
| cmd/xianyu | 独立闲鱼兼容层 |
| cmd/review | 按原单凭证恢复查单的运维工具 |
| cmd/server | 单进程入口、启动检查、优雅关闭 |
| internal/api、internal/config | 路由、认证、响应和环境配置 |
| internal/procurement | 采购请求校验，持久化采购状态机与对账 |
| internal/catalog、internal/wallet、internal/delivery | 商品元数据、钱包与交付 |
| internal/supplier/g2bulk、internal/scheduler | 供应商客户端及后台恢复任务 |
| internal/repository、migrations | PostgreSQL 连接与自动迁移 |
| tests/integration、deploy | HTTP 集成测试和容器部署 |

[架构设计](系统架构设计.md) · [接口清单](接口清单.md) · [实施任务](实施任务清单.md) · [闲鱼接入](闲鱼自动发货MVP实施方案.md)
