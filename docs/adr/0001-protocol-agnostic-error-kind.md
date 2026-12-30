# 业务错误采用协议无关的 Error Kind，由 httpx 负责 HTTP 状态映射

Quay 在 `errs` 的**错误模板**中声明与传输协议无关的**错误类别**（Error Kind，如 `NotFound`、`Conflict`、`Internal`）。`httpx` 维护默认的 `Error Kind → HTTP 状态码` 映射并允许应用覆写。**业务错误码**可按领域自由编排，未来扩展 gRPC 或异步任务消费时无需修改错误定义。

## Considered Options

- **在错误模板中直接携带 HTTP 状态码（如 `lrpc` 做法）**：虽然少一层映射，但会让基础错误包耦合 HTTP 语义，跨协议复用或统一日志分级时缺乏协议无关分类。
- **按固定号段编码 HTTP 状态（如 `404xxx -> 404`）**：这会将传输协议状态写入长期对外承诺的业务错误码，限制各业务域的命名。
- **仅在 `httpx` 启动时逐条注册 `Business Code → HTTP Status` 映射表**：新增错误模板极易遗漏注册导致退化为 500，维护成本高。

## Consequences

- `errs` 不依赖 `net/http`，仅使用 Go 标准库即可独立编译运行。
- 应用只需为**错误模板**选择 10 个内置 **Error Kind** 之一即可获得合理的默认 HTTP 状态码与日志分级；特殊接口仍可在 `httpx` 侧覆写映射。

## v1.2 兼容性决策

[工单 #11](https://github.com/yuqianzhong/quay/issues/11) 选择保留 v1 模块路径，将业务错误码从整数迁移为带领域前缀的字符串。这是一次不向后兼容的小版本变更，偏离了仓库通常遵循的语义化版本约定。升级方须同步调整 Go 调用点和客户端 JSON 解码逻辑。错误类别与 HTTP 状态映射保持不变。
