package httpservice

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/yuqianzhong/quay/config"
	"github.com/yuqianzhong/quay/httpx"
	"github.com/yuqianzhong/quay/log"
)

// EnvPrefix 是示例服务环境变量配置层使用的统一前缀。
const EnvPrefix = "QUAY_EXAMPLE"

// Config 定义 HTTP 示例服务与独立迁移命令共用的顶层配置结构。
type Config struct {
	HTTP     httpx.ServerOptions `json:"http"     koanf:"http"`
	Log      log.Options         `json:"log"      koanf:"log"`
	Database DatabaseConfig      `json:"database" koanf:"database"`
}

// Validate 汇总 HTTP、日志和数据库配置的校验错误。
func (c *Config) Validate() error {
	if c == nil {
		return errors.New("httpservice: nil config")
	}
	return errors.Join(c.HTTP.Validate(), c.Log.Validate(), c.Database.Validate())
}

// DatabaseConfig 定义 MySQL 数据库连接与连接池配置。
type DatabaseConfig struct {
	DSN             config.Secret `json:"dsn"               koanf:"dsn"`
	MaxOpenConns    int           `json:"max_open_conns"    koanf:"max_open_conns"`
	MaxIdleConns    int           `json:"max_idle_conns"    koanf:"max_idle_conns"`
	ConnMaxLifetime time.Duration `json:"conn_max_lifetime" koanf:"conn_max_lifetime"`
}

// Validate 校验 MySQL DSN、连接池大小和连接生命周期。
func (d *DatabaseConfig) Validate() error {
	if d == nil {
		return errors.New("httpservice: nil database config")
	}
	var errs []error
	dsn := d.DSN.Value()
	if strings.TrimSpace(dsn) == "" {
		errs = append(errs, errors.New("httpservice: database dsn must not be empty"))
	} else if _, err := mysql.ParseDSN(dsn); err != nil {
		errs = append(errs, errors.New("httpservice: invalid mysql dsn"))
	}
	if d.MaxOpenConns < 1 {
		errs = append(errs, errors.New("httpservice: max_open_conns must be positive"))
	}
	if d.MaxIdleConns < 0 {
		errs = append(errs, errors.New("httpservice: max_idle_conns must not be negative"))
	}
	if d.MaxIdleConns > d.MaxOpenConns {
		errs = append(errs, fmt.Errorf("httpservice: max_idle_conns (%d) must not exceed max_open_conns (%d)", d.MaxIdleConns, d.MaxOpenConns))
	}
	if d.ConnMaxLifetime < 0 {
		errs = append(errs, errors.New("httpservice: conn_max_lifetime must not be negative"))
	}
	return errors.Join(errs...)
}

// DefaultConfig 返回携带生产安全默认值的示例服务配置。
func DefaultConfig() *Config {
	logOpts := *log.NewOptions()
	logOpts.Service = "quay-example"
	return &Config{
		HTTP: *httpx.NewServerOptions(),
		Log:  logOpts,
		Database: DatabaseConfig{
			MaxOpenConns:    10,
			MaxIdleConns:    5,
			ConnMaxLifetime: 5 * time.Minute,
		},
	}
}

// LoadConfig 按“默认值 → YAML → 环境变量 → 显式覆盖”四层配置层加载并校验示例服务配置。
// 当 configFile 为空时跳过 YAML 配置层，仅凭环境变量与显式覆盖层启动。
func LoadConfig(configFile string, overrides map[string]any) (*Config, error) {
	cfg := DefaultConfig()
	opts := make([]config.Option, 0, 3)
	if configFile != "" {
		opts = append(opts, config.WithFile(configFile))
	}
	opts = append(opts, config.WithEnvPrefix(EnvPrefix))
	if len(overrides) > 0 {
		opts = append(opts, config.WithOverrides(overrides))
	}
	if err := config.Load(cfg, opts...); err != nil {
		return nil, err
	}
	return cfg, nil
}
