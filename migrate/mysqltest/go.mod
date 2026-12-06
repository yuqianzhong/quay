module github.com/yuqianzhong/quay/migrate/mysqltest

go 1.27

require (
	github.com/go-sql-driver/mysql v1.11.0
	github.com/pressly/goose/v3 v3.30.2
	github.com/yuqianzhong/quay v0.0.0
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/mfridman/interpolate v0.2.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)

replace github.com/yuqianzhong/quay => ../..
