module github.com/songfei1983/open-ads/dsp

go 1.27.5

require filippo.io/edwards25519 v1.2.0 // indirect

require (
	github.com/go-sql-driver/mysql v1.11.0
	github.com/songfei1983/open-ads/identity v0.0.0
	golang.org/x/image v0.49.0
)

replace github.com/songfei1983/open-ads/identity => ../identity
