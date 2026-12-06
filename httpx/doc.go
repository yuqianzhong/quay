// Package httpx 提供面向原生 chi.Router 与标准 http.Handler 的 HTTP 服务端运行时、
// 标准中间件链（RequestID、TrustedProxyIP、AccessLog、Recoverer）、/healthz 存活探针、
// 优雅关停、错误状态映射、错误返回型 Handler 适配器、统一错误写出与 JSON 编解码辅助能力。
package httpx
