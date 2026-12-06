package log

import (
	"context"
	"log/slog"
	"slices"
	"time"
)

// 在 Quay 各包之间共享的规范上下文字段键名。
const (
	RequestIDKey = "request_id"
	ClientIPKey  = "client_ip"
)

type contextAttrsKey struct{}
type contextAttrsInjectedKey struct{}

type injectedRecord struct {
	time  time.Time
	pc    uintptr
	level slog.Level
	msg   string
}

func (a injectedRecord) matches(r slog.Record) bool {
	return a.pc == r.PC && a.level == r.Level && a.msg == r.Message && a.time.Equal(r.Time)
}

// WithAttrs 返回携带指定上下文属性的派生 context。
// 空 slog.Attr 与空分组会被忽略；同名非空键以后写入者为准覆盖旧值。
// 底层切片采用写时复制（copy-on-write），确保并发派生互不干扰。
func WithAttrs(ctx context.Context, attrs ...slog.Attr) context.Context {
	if !hasEffectiveAttr(attrs) {
		return ctx
	}

	if ctx == nil {
		ctx = context.Background()
	}

	existing := contextAttrsRaw(ctx)
	merged := make([]slog.Attr, len(existing), len(existing)+len(attrs))
	copy(merged, existing)

	for _, a := range attrs {
		merged = mergeContextAttr(merged, a)
	}

	merged = slices.Clip(merged)
	return context.WithValue(ctx, contextAttrsKey{}, merged)
}

func hasEffectiveAttr(attrs []slog.Attr) bool {
	for _, a := range attrs {
		if a.Equal(slog.Attr{}) {
			continue
		}
		if a.Value.Kind() == slog.KindGroup {
			if hasEffectiveAttr(a.Value.Group()) {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func mergeContextAttr(merged []slog.Attr, a slog.Attr) []slog.Attr {
	if a.Equal(slog.Attr{}) {
		return merged
	}
	if a.Value.Kind() == slog.KindGroup {
		if a.Key == "" {
			for _, ga := range a.Value.Group() {
				merged = mergeContextAttr(merged, ga)
			}
			return merged
		}
		if !hasEffectiveAttr(a.Value.Group()) {
			return merged
		}
	}
	if a.Key != "" {
		for i := range merged {
			if merged[i].Key == a.Key {
				merged[i] = a
				return merged
			}
		}
	}
	return append(merged, a)
}

// AttrsFromContext 返回 ctx 中已去重的上下文属性的防御性副本；
// 若未设置则返回 nil。
func AttrsFromContext(ctx context.Context) []slog.Attr {
	raw := contextAttrsRaw(ctx)
	if len(raw) == 0 {
		return nil
	}
	return slices.Clone(raw)
}

func contextAttrsRaw(ctx context.Context) []slog.Attr {
	if ctx == nil {
		return nil
	}
	attrs, _ := ctx.Value(contextAttrsKey{}).([]slog.Attr)
	return attrs
}

// WithRequestID 在 id 非空时向 ctx 附加规范上下文字段 "request_id"。
func WithRequestID(ctx context.Context, id string) context.Context {
	return withStringAttr(ctx, RequestIDKey, id)
}

// WithClientIP 在 ip 非空时向 ctx 附加规范上下文字段 "client_ip"。
func WithClientIP(ctx context.Context, ip string) context.Context {
	return withStringAttr(ctx, ClientIPKey, ip)
}

// RequestIDFromContext 返回 ctx 中保存的规范上下文字段 "request_id"；
// 若不存在则返回空字符串。
func RequestIDFromContext(ctx context.Context) string {
	return stringAttrFromContext(ctx, RequestIDKey)
}

// ClientIPFromContext 返回 ctx 中保存的规范上下文字段 "client_ip"；
// 若不存在则返回空字符串。
func ClientIPFromContext(ctx context.Context) string {
	return stringAttrFromContext(ctx, ClientIPKey)
}

func withStringAttr(ctx context.Context, key, val string) context.Context {
	if val == "" {
		return ctx
	}
	return WithAttrs(ctx, slog.String(key, val))
}

func stringAttrFromContext(ctx context.Context, key string) string {
	for _, a := range contextAttrsRaw(ctx) {
		if a.Key == key {
			v := a.Value.Resolve()
			if v.Kind() == slog.KindString {
				return v.String()
			}
			return ""
		}
	}
	return ""
}

type handlerOp struct {
	group string
	attrs []slog.Attr
}

type contextHandler struct {
	root    slog.Handler
	current slog.Handler
	ops     []handlerOp
}

// NewContextHandler 包装 h，使其在 Handle 中提取 ctx 携带的上下文属性，
// 并始终将其输出在每条日志记录顶层，即使调用方通过 WithGroup 派生了分组记录器。
func NewContextHandler(h slog.Handler) slog.Handler {
	if h == nil {
		h = slog.DiscardHandler
	}
	return &contextHandler{
		root:    h,
		current: h,
	}
}

func (h *contextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.current.Enabled(ctx, level)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	ctxAttrs := contextAttrsRaw(ctx)
	if len(ctxAttrs) == 0 {
		return h.current.Handle(ctx, r)
	}
	if injected, ok := ctx.Value(contextAttrsInjectedKey{}).(injectedRecord); ok && injected.matches(r) {
		return h.current.Handle(ctx, r)
	}

	target := h.root.WithAttrs(slices.Clone(ctxAttrs))
	for _, op := range h.ops {
		if op.group != "" {
			target = target.WithGroup(op.group)
		} else {
			target = target.WithAttrs(slices.Clone(op.attrs))
		}
	}
	marker := injectedRecord{time: r.Time, pc: r.PC, level: r.Level, msg: r.Message}
	return target.Handle(context.WithValue(ctx, contextAttrsInjectedKey{}, marker), r)
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	resolved := resolveAttrs(attrs)
	ops := append(slices.Clip(h.ops), handlerOp{attrs: resolved})

	return &contextHandler{
		root:    h.root,
		current: h.current.WithAttrs(slices.Clone(resolved)),
		ops:     ops,
	}
}

func resolveAttrs(attrs []slog.Attr) []slog.Attr {
	resolved := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		resolved[i] = resolveAttr(a)
	}
	return resolved
}

func resolveAttr(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	if a.Value.Kind() == slog.KindGroup {
		group := a.Value.Group()
		if len(group) > 0 {
			a.Value = slog.GroupValue(resolveAttrs(group)...)
		}
	}
	return a
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	ops := append(slices.Clip(h.ops), handlerOp{group: name})

	return &contextHandler{
		root:    h.root,
		current: h.current.WithGroup(name),
		ops:     ops,
	}
}
