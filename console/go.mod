module github.com/songfei1983/open-ads/console

go 1.27.5

require (
	github.com/go-sql-driver/mysql v1.11.0
	github.com/songfei1983/open-ads/identity v0.0.0
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
)

replace github.com/songfei1983/open-ads/identity => ../identity
