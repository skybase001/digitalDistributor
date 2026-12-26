# 闲鱼自动发货 MVP 实施方案 v0.2

闲鱼是 [digitalDistributor](系统架构设计.md) 的首个调用方。本方案依赖[接口清单](接口清单.md)的 A05–A08。核心服务不登录闲鱼，不接收平台事件，不读取买家身份，也不确认平台发货。

实现入口为 cmd/xianyu，启动见[运行手册](docs/运行手册.md)。

## 1. 接入方式

沿用闲鱼项目的 API 卡券规则。在调用侧部署小型兼容层，承接原方案的 `POST /api/v1/xianyu/cards`。该路径属于兼容层的域名，不计入采购服务的 8 个路由。若直接修改闲鱼项目，可在项目内部完成相同转换并省略该 HTTP 入口。

```mermaid
sequenceDiagram
  participant X as 闲鱼系统
  participant B as 调用侧兼容层
  participant D as digitalDistributor
  X->>X: 核实已付款、待发货、未取消
  X->>B: API 卡券请求
  B->>D: POST /api/v1/orders
  alt SUCCESS 且已取得卡密
    D-->>B: 返回交付内容
    B-->>X: success 和 content
    X->>X: 核对买家、发送卡密、确认发货
  else PENDING
    D-->>B: 202 和 order_id
    B-->>X: pending，暂不发货
    X->>B: 核实仍待发货后重新触发
    B->>D: 查询原订单和领取结果
    B-->>X: 就绪后返回原卡密
  end
```

## 2. 闲鱼端配置

一个店铺，支持单规格和多规格，每单一件。店铺密钥仅供闲鱼系统访问兼容层，采购服务另配独立凭证，授予 orders:create、orders:read、delivery:read 以及允许购买的商品和限额，无需余额权限。

- 选择 API 卡券，HTTPS POST，静态请求头 `Authorization: Bearer <店铺专用密钥>`，使用 JSON 请求体。
- 启用 `strict_response=true`，指定 `content_field=content`。配置的超时应大于兼容层同步等待时间并留足网络余量。
- 禁用多件与未付款的触发路径。模板示例采用参考仓库中的单花括号占位符。

```json
{
  "shop_id": "{cookie_id}",
  "order_id": "{order_id}",
  "item_id": "{item_id}",
  "buyer_id": "{buyer_id}",
  "quantity": "{order_quantity}"
}
```

核对密钥绑定的店铺与账号标识，缺少字段、占位符未替换、数量非 1、商品未知均拒绝。order_quantity 依赖调用方读取订单详情，先在联调中核实。仅由可信闲鱼系统确认付款，普通买家不得直接调用。

### 多规格单件发货

同一个闲鱼商品 ID 只配置一次。单规格商品沿用原格式，多规格商品在 specs 中按闲鱼实际规格值分别设置采购商品和美元限价。以下为示例，替换商品 ID 和 SKU，核对采购白名单及限额。

```bash
export XY_ITEMS_JSON='{
  "单规格商品ID": {"product_id":"psn_us_1","max_unit_price":"1.20"},
  "多规格商品ID": {
    "spec_name":"面值",
    "specs":{
      "300 HKD":{"sku_id":"A","product_id":"itunes_hkd_300","max_unit_price":"45"},
      "500 HKD":{"sku_id":"B","product_id":"itunes_hkd_500","max_unit_price":"75"},
      "1000 HKD":{"sku_id":"C","product_id":"itunes_hkd_1000","max_unit_price":"140"}
    }
  }
}'
```

多规格请求示例，规格信息由调用方从已付款的订单明细获取。

```json
{"shop_id":"店铺账号","order_id":"订单号","buyer_id":"买家ID","item_id":"多规格商品ID","quantity":"1","spec_name":"面值","spec_value":"500 HKD","sku_id":"B"}
```

- 至少提供 spec_value 或 sku_id。无 SKU 时可在配置和请求中同时省略 sku_id。规格值按原文精确匹配，包括空格和大小写。spec_name 可选，配置和请求都提供时须一致。
- 有 sku_id 时优先按它查找，未知 SKU、值冲突、缺少规格或单规格商品误传规格均返回 422，不发起采购。单个商品内各 sku_id 必须唯一。
- 启动自动为 xy_requests 增加 spec_name、spec_value 和 sku_id 三列，旧记录默认空字符串。首次升级需要表修改权限。重试按首次绑定的规格及采购快照处理，修改规格名称、值或 SKU 前先处理在途订单。
- 若调用方只能传 item_id，需先在调用方接入订单规格字段。延迟单继续用原单重试。

## 3. 请求转换

兼容层维护以下配置，示例值仅用于测试。

| 输入 | 处理 | 采购字段 |
|---|---|---|
| shop_id、order_id | 由稳定店铺编号、零字节分隔符与原订单号生成 SHA-256 摘要，前缀 xy_。账号凭证轮换不改变编号 | external_order_id |
| item_id | 由店铺、商品和选中规格共同查表，使用采购服务商品 ID | product_id |
| quantity | 严格校验并转整数 | quantity |
| 店铺商品配置 | 使用采购币种及成本上限，禁止从买家输入读取 | currency、max_unit_price |
| buyer_id | 仅在调用侧绑定和核对领取对象 | 不传入采购服务 |

兼容层首次受理时持久化店铺、闲鱼订单号、买家绑定、商品及采购参数快照，唯一键为稳定店铺编号与闲鱼订单号。拒绝同单更换买家、商品或规格。保存返回的内部订单号，不保存明文卡密。配置修改后重试仍使用原快照。

发送给采购服务的请求示例为 `POST /api/v1/orders`。

```json
{
  "external_order_id": "xy_示例摘要",
  "product_id": "prod_10001",
  "quantity": 1,
  "max_unit_price": "9.80",
  "currency": "USD"
}
```

## 4. 结果转换与恢复

| 采购侧结果 | 兼容层动作 | 给闲鱼 API 卡券的响应 |
|---|---|---|
| SUCCESS 且有一条非空卡密 | 读取 delivery[0].code | HTTP 200 `{"status":"success","content":"EXAMPLE-ONLY"}` |
| SUCCESS 未内联交付内容 | 用 A07 领取，校验归属和数量，权限错误告警 | 仅领取成功才返回 success |
| PENDING 或等待超时 | 保存原订单号，按 A06 查询 | HTTP 200 `{"status":"pending","message":"采购处理中"}` |
| 创建响应丢失 | 用 A08 按 external_order_id 找回，必要时以原参数重放 A05 | 未查清时返回 pending 并告警 |
| FAILED、MANUAL_REVIEW、参数冲突或卡密异常 | 停止发货，保留订单供人工核查 | HTTP 422 `{"status":"failed","message":"需人工核查"}` |
| 店铺鉴权失败 | 不调用采购服务 | HTTP 401，不含卡密 |

**不要把采购服务的 202 直接透传。** 参考仓库严格模式以 HTTP 200 解析等待态。本次 API 卡券请求收到 pending 后不自动重试。采购服务后台查单成功不会主动给买家发消息。

- 即时单由闲鱼系统确认收件对象、订单仍有效且未发货，再发送卡密并记录回执。已发消息但平台回写失败时仅补写状态。
- 延迟单首期由运营核实后重新触发同一订单，先验证入口可用。需要无人值守时在闲鱼侧增加定时重触发，复用原订单、遵守 Retry-After，截止时间后告警。发送结果未知时先查回执，不能核实则转人工。
- 已取消或退款时停止向买家交付，已发生的采购单独核查。采购防重无法替代闲鱼端的消息防重。两端均禁止记录明文卡密、凭证及原始响应。

## 5. 联调验收

- [ ] 用假卡密验证模板、店铺密钥、付款触发、消息格式和发货回执。
- [ ] 重复触发、修改买家、修改映射、创建响应丢失，验证不重购、不错发。
- [ ] 模拟延迟成功、失败退款、订单取消、权限不足，确认等待和错误均不会作为卡密发送。
- [ ] 分别记录采购成功、买家消息和平台发货状态。延迟重触发未验证前仅宣称即时单自动交付。

## 6. 参考实现

- [API 卡券请求、超时与等待态](https://github.com/SKYWALKER-STAR/xianyu-auto-reply-fix/blob/HEAD/XianyuAutoAsync.py#L13800-L14029)
