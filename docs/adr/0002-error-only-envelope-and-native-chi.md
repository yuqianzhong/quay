# httpx 仅对错误响应统一 JSON 结构并保留原生 chi 路由

我们决定 `httpx` 不对成功响应强制套用 `{code, message, data}` 统一信封——业务接口直接返回所需 HTTP 状态码与 JSON 载荷，仅错误响应统一输出 `{"code", "message"}` 并通过 `X-Request-ID` 响应头提供排查标识；同时路由层直接暴露原生 `chi.Router` 与标准 `http.Handler`，仅通过可选的错误型 Handler 适配器与辅助函数衔接统一错误处理。这样既保留 REST / 标准 `net/http` 中间件生态的无摩擦互操作，又避免把调用方锁死在二次封装的私有路由 DSL 中。

## Considered Options

- **所有成功与失败响应统一包裹 `{code, message, data}` 信封**：与传统 RPC 风格一致，但在 HTTP 语义下会与 `204 No Content`、分页/流式接口或标准 OpenAPI/REST 客户端习惯冲突，且迫使每个成功响应做额外包装。
- **在 `httpx` 中封装私有路由 DSL 隐藏 `chi.Router`**：虽然能让所有路由默认返回 `error`，但会隔断标准 `http.Handler` 与第三方 chi 中间件的直接接入，并增加长期 API 维护面。

## Consequences

- 业务代码可自由混用普通 `http.Handler`、标准中间件与 `httpx` 提供的错误型 Handler 适配器。
- 客户端需依据 HTTP 状态码判断成败，在失败时解析 `{"code", "message"}` 并记录 `X-Request-ID`。
