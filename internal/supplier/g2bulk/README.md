# G2Bulk 适配器

契约来源为 [G2Bulk OpenAPI](https://api.g2bulk.com/openapi.json)。每进程复用一个 Client。固定 HTTPS 主机，不跟随跳转或响应里的 poll_url。请求超时 8 秒，按进程限制请求并共享 429 冷却期。调用方收到限流时遵循 Retry-After，客户端不自动重放采购。

| Go 方法 | 上游接口 | 验证方式 |
|---|---|---|
| Categories、Products、Product | GET /v1/category、/v1/products、/v1/products/{id} | 真实公开 GET 与模拟测试 |
| Balance | GET /v1/getMe | 模拟账户，不读取或返回个人资料 |
| Purchase | POST /v1/products/{id}/purchase | 模拟扣款，经订单服务防重后调用 |
| Delivery | GET /v1/orders/{uid}/delivery | 模拟 200、202、410 |
| Orders、Transactions | GET /v1/orders、/v1/transactions | 模拟分页，仅供内部对账 |

## 读取配置

设置 G2BULK_PUBLIC_CATALOG=true 可无供应商密钥读取公开目录。设置 G2BULK_API_KEY 自动启用目录及余额，使用 X-API-Key 认证。当前本地 API_KEY 可读取整个账号的余额，仅限可信调用方。两项均未设置时不会访问上游。

本地商品 ID 暂用 prod_ 加上游数字 ID，分类 ID 为十进制字符串。报价与钱包使用 USD，面额币种和区域缺少可靠来源，返回 null。区域和面额币种来自 PRODUCTS_JSON。库存 -1 为不限量，缺失按不可购买处理。列表按 ID 排序后分页，游标绑定调用方和筛选条件，需沿用原筛选条件。

## 采购接入前提

1. 业务层须先持久化不可变 Intent、外部订单号和本地占款。Reference 只用内部单号。FirstAttempt 为首次可能发送时间，不能因重启刷新。每次均核对余额、商品、库存和美元单价。供应商不支持请求内锁价，硬性成交限价业务禁止使用。
2. 只在首次发送起 29 分钟内允许提交，给上游 30 分钟幂等期留出余量。复用原 X-Idempotency-Key 和相同参数。有 UID 时仅用 Delivery 查询。对已发送未决单，后续核价失败不能证明原请求未扣款。
3. ErrUnknown 需冻结并对账，ErrMismatch 必须人工核对，禁止换键重购。PENDING 每 2–5 秒查一次。REFUNDED 单独核对钱包流水。COMPLETED 核对卡密数量后须加密保存，禁止记录完整 Result、请求密钥和响应体。
4. 本模块不负责跨进程防重、订单恢复和卡密持久化。相关能力由 internal/procurement 和 internal/delivery 实现。
