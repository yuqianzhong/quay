// Command server 是 Quay HTTP 示例服务的可执行入口，显式组装配置加载、日志初始化、数据库连接、原生 chi 路由与优雅关停。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/yuqianzhong/quay/config"
	"github.com/yuqianzhong/quay/examples/httpservice"
	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/log"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	var (
		configPath string
		addrFlag   string
		levelFlag  string
		dsnFlag    string
	)
	flag.StringVar(&configPath, "config", "", "YAML 配置文件路径（留空时仅使用环境变量与命令行覆盖）")
	flag.StringVar(&addrFlag, "addr", "", "覆盖 HTTP 监听地址（例如 127.0.0.1:8080）")
	flag.StringVar(&levelFlag, "log-level", "", "覆盖日志级别（debug|info|warn|error）")
	flag.StringVar(&dsnFlag, "dsn", "", "覆盖 MySQL DSN")
	flag.Parse()

	overrides := make(map[string]any)
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "addr":
			overrides["http.addr"] = addrFlag
		case "log-level":
			overrides["log.level"] = levelFlag
		case "dsn":
			overrides["database.dsn"] = dsnFlag
		}
	})

	cfg, err := httpservice.LoadConfig(configPath, overrides)
	if err != nil {
		return err
	}

	cleanup, err := log.Init(&cfg.Log)
	if err != nil {
		return err
	}
	defer func() { _ = cleanup() }()

	snap, err := config.NewSnapshot(cfg)
	if err != nil {
		return err
	}
	slog.Info("config loaded", slog.Any("config", snap))

	pingCtx, cancelPing := context.WithTimeout(context.Background(), 10*time.Second)
	db, err := httpservice.OpenMySQL(pingCtx, cfg.Database)
	cancelPing()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	logger := slog.Default()
	eh := httpx.NewErrorHandler(httpx.WithLogger(logger))
	store := httpservice.NewMySQLNoteStore(db)
	router := httpservice.NewRouter(store, logger, eh)

	srv, err := httpx.NewServer(&cfg.HTTP, router, httpx.WithServerLogger(logger), httpx.WithServerErrorHandler(eh))
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	slog.Info("http server starting", slog.String("addr", srv.Addr()))
	if err := srv.Run(ctx); err != nil {
		slog.Error("http server stopped with error", slog.Any("error", err))
		return err
	}
	slog.Info("http server stopped cleanly")
	return nil
}
