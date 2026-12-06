package httpservice

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yuqianzhong/quay/examples/httpservice/migrations"
	"github.com/yuqianzhong/quay/migrate"
)

// RunMigrateCommand 解析并执行示例服务的独立数据库迁移子命令（up、status、down、down-to）。
// 支持通过 -config、-dsn、-dir 与 -table 覆盖配置来源与迁移脚本目录，并将执行结果输出至 stdout。
func RunMigrateCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fsFlags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fsFlags.SetOutput(stderr)

	configPath := fsFlags.String("config", "", "YAML 配置文件路径（留空时仅使用环境变量与显式参数）")
	dsnOverride := fsFlags.String("dsn", "", "显式覆盖 MySQL DSN")
	dirOverride := fsFlags.String("dir", "", "自定义 SQL 迁移脚本目录（留空时使用内置嵌入迁移脚本）")
	tableName := fsFlags.String("table", "", "自定义迁移版本记录表名（默认 goose_db_version）")

	if err := fsFlags.Parse(args); err != nil {
		return err
	}

	rest := fsFlags.Args()
	if len(rest) == 0 {
		return errors.New("migrate: missing subcommand (expected one of: up, status, down, down-to <version>)")
	}

	subcmd := strings.ToLower(strings.TrimSpace(rest[0]))
	parseSubcmd, ok := migrateSubcommands[subcmd]
	if !ok {
		return fmt.Errorf("migrate: unsupported subcommand %q (expected one of: up, status, down, down-to)", subcmd)
	}
	action, err := parseSubcmd(rest[1:])
	if err != nil {
		return err
	}

	var dsnSet bool
	fsFlags.Visit(func(f *flag.Flag) {
		if f.Name == "dsn" {
			dsnSet = true
		}
	})

	overrides := make(map[string]any)
	if dsnSet {
		if strings.TrimSpace(*dsnOverride) == "" {
			return errors.New("migrate: -dsn must not be empty")
		}
		overrides["database.dsn"] = *dsnOverride
	}

	cfg, err := LoadConfig(*configPath, overrides)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.Database.DSN) == "" {
		return errors.New("migrate: database dsn must not be empty")
	}

	migFS := migrations.FS()
	if strings.TrimSpace(*dirOverride) != "" {
		migFS = os.DirFS(*dirOverride)
	}

	db, err := OpenMySQL(ctx, cfg.Database)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	migOpts := make([]migrate.Option, 0, 1)
	if strings.TrimSpace(*tableName) != "" {
		migOpts = append(migOpts, migrate.WithTableName(*tableName))
	}

	migrator, err := migrate.New(db, migrate.DialectMySQL, migFS, migOpts...)
	if err != nil {
		return err
	}

	return action(ctx, migrator, stdout)
}

type migrateAction func(ctx context.Context, migrator *migrate.Migrator, stdout io.Writer) error

type migrateSubcommandParser func(args []string) (migrateAction, error)

var migrateSubcommands = map[string]migrateSubcommandParser{
	"up": func(args []string) (migrateAction, error) {
		if err := requireNoArgs("up", args); err != nil {
			return nil, err
		}
		return func(ctx context.Context, migrator *migrate.Migrator, stdout io.Writer) error {
			results, err := migrator.Up(ctx)
			if err != nil {
				return formatMigrationError(err)
			}
			if len(results) == 0 {
				_, _ = fmt.Fprintln(stdout, "no pending migrations")
				return nil
			}
			writeMigrationResults(stdout, "applied", results)
			return nil
		}, nil
	},
	"status": func(args []string) (migrateAction, error) {
		if err := requireNoArgs("status", args); err != nil {
			return nil, err
		}
		return func(ctx context.Context, migrator *migrate.Migrator, stdout io.Writer) error {
			statuses, err := migrator.Status(ctx)
			if err != nil {
				return err
			}
			for _, st := range statuses {
				appliedAt := "-"
				if !st.AppliedAt.IsZero() {
					appliedAt = st.AppliedAt.UTC().Format(time.RFC3339)
				}
				_, _ = fmt.Fprintf(stdout, "%d\t%s\t%s\t%s\n", st.Version, st.State, st.Filename, appliedAt)
			}
			return nil
		}, nil
	},
	"down": func(args []string) (migrateAction, error) {
		if err := requireNoArgs("down", args); err != nil {
			return nil, err
		}
		return func(ctx context.Context, migrator *migrate.Migrator, stdout io.Writer) error {
			res, err := migrator.Down(ctx)
			if err != nil {
				return formatMigrationError(err)
			}
			if res != nil {
				writeMigrationResult(stdout, "rolled-back", *res)
			}
			return nil
		}, nil
	},
	"down-to": func(args []string) (migrateAction, error) {
		if len(args) != 1 {
			return nil, errors.New("migrate: subcommand \"down-to\" requires a target version")
		}
		targetVersion, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || targetVersion < 0 {
			return nil, fmt.Errorf("migrate: invalid target version %q: must be a non-negative integer", args[0])
		}
		return func(ctx context.Context, migrator *migrate.Migrator, stdout io.Writer) error {
			results, err := migrator.DownTo(ctx, targetVersion)
			if err != nil {
				return formatMigrationError(err)
			}
			if len(results) == 0 {
				_, _ = fmt.Fprintf(stdout, "already at or below version %d\n", targetVersion)
				return nil
			}
			writeMigrationResults(stdout, "rolled-back", results)
			return nil
		}, nil
	},
}

func requireNoArgs(subcmd string, args []string) error {
	if len(args) != 0 {
		return fmt.Errorf("migrate: subcommand %q takes no positional arguments", subcmd)
	}
	return nil
}

func writeMigrationResults(stdout io.Writer, action string, results []migrate.Result) {
	for _, r := range results {
		writeMigrationResult(stdout, action, r)
	}
}

func writeMigrationResult(stdout io.Writer, action string, r migrate.Result) {
	_, _ = fmt.Fprintf(stdout, "%s\t%d\t%s\t%s\n", action, r.Version, r.Filename, r.Duration.Round(time.Millisecond))
}

func formatMigrationError(err error) error {
	if migErr, ok := errors.AsType[*migrate.MigrationError](err); ok {
		return fmt.Errorf(
			"migration %s failed at version %d (%s): %w",
			migErr.Direction,
			migErr.Version,
			migErr.Filename,
			migErr,
		)
	}
	return err
}
