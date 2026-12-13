module github.com/songfei1983/open-ads/dsp

go 1.27.5

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	golang.org/x/sync v0.24.0 // indirect
	golang.org/x/text v0.43.0 // indirect
)

require (
	github.com/go-sql-driver/mysql v1.10.1
	github.com/songfei1983/open-ads/identity v0.0.0
	github.com/songfei1983/open-ads/pgstore v0.0.0
	golang.org/x/image v0.47.0
)

replace github.com/songfei1983/open-ads/identity => ../identity

replace github.com/songfei1983/open-ads/pgstore => ../pgstore
