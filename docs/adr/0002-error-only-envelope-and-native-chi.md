# httpx 仅对错误响应统一 JSON 结构并保留原生 chi 路由

业务接口直接返回所需的成功状态码与 JSON 载荷。`httpx` 仅对错误响应统一输出 `code` 和 `message`，并通过 `X-Request-ID` 响应头提供排查标识。自 v1.2 起，`code` 为字符串业务错误码，响应可附带 `params` 对象供客户端插值。

路由层直接暴露原生 `chi.Router` 与标准 `http.Handler`，通过可选的错误型 Handler 适配器与辅助函数衔接统一错误处理，保留与标准 `net/http` 中间件的互操作能力。

## Considered Options

- **所有成功与失败响应统一包裹 `{code, message, data}` 信封**：与传统 RPC 风格一致，但在 HTTP 语义下会与 `204 No Content`、分页/流式接口或标准 OpenAPI/REST 客户端习惯冲突，且迫使每个成功响应做额外包装。
- **在 `httpx` 中封装私有路由 DSL 隐藏 `chi.Router`**：虽然能让所有路由默认返回 `error`，但会隔断标准 `http.Handler` 与第三方 chi 中间件的直接接入，并增加长期 API 维护面。

## Consequences

- 业务代码可自由混用普通 `http.Handler`、标准中间件与 `httpx` 提供的错误型 Handler 适配器。
- 客户端依据 HTTP 状态码判断成败，失败时解析 `code`、`message` 和可选的 `params`，并记录 `X-Request-ID`。
