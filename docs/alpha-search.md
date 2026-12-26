# 独立网页搜索

用有模型分组权限的 API Key 请求 `POST /alpha/search` 或 `POST /v1/alpha/search`。两条路径使用相同的鉴权、模型路由和按次计费规则。若客户端的 Base URL 已包含 `/v1`，只需追加 `/alpha/search`。

```bash
curl "$BASE_URL/alpha/search" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  --data '{"model":"gpt-6-astra","id":"search-1","commands":{"search_query":[{"q":"OpenAI news","recency":1}]}}'
```

将示例的模型名换成当前 API Key 有权调用的搜索模型。必须提供非空字符串 `model`。支持 `id`、`input`、`commands`、`reasoning`、`settings` 等搜索参数。服务按渠道配置映射模型名。请求不支持 `channel_id` 或 `stream: true`。

成功时返回号池的原始 JSON，包括可用的 `output`、`encrypted_output` 和 `results`。每次成功请求收取 ¥0.01，同一次请求内的多个搜索词和内部重试只计一次。聊天模型的 token 单价、加速倍率及会员折扣不参与本接口计费。失败会退还预扣金额，包括上游返回 HTTP 200 但内容为错误或没有有效搜索结果的情况。

## 运维设置

在 API 进程中设置 `ALPHA_SEARCH_ORIGIN` 为支持独立搜索的 Sub2API HTTPS 源站，例如 `https://pool.example.com`，不含路径。未配置时没有可选的搜索渠道。仅已启用、绑定号池、使用 `responses` 协议和 POST 且无请求或响应脚本的同源渠道参与路由。每个号池 Key 的地址覆盖也必须同源。上游请求发送到该源站的 `/v1/alpha/search`。

可在渠道的 `billing_config` 里设置非负整数 `alpha_search_cost_per_call`，单位为百万分之一元，仅用于内部成本统计。未设置时账本中的该项成本记为 0，不能用来推断号池真实费用。用户售价不受此配置影响。

接口不依赖新数据库表。部署时同步替换服务程序和 Nginx 路由，保留原有的站点、存储和队列配置。
