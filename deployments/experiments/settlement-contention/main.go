// settlement-contention measures synthetic transactions on a disposable database.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	rate         = 300
	connections  = 16
	accountCount = 64
	amount       = 4200
	deadline     = 300 * time.Millisecond
)

type queries struct {
	lockLease, lockAccount, updateLease, updateAccount, settle, win string
}

func statements(driver string) queries {
	if driver == "pgx" {
		return queries{
			"SELECT consumed FROM poc_lease WHERE id=$1 FOR UPDATE",
			"SELECT spent FROM poc_account WHERE id=$1 FOR UPDATE",
			"UPDATE poc_lease SET consumed=consumed+$1 WHERE id=$2 AND consumed<=cap-4200",
			"UPDATE poc_account SET spent=spent+$1 WHERE id=$2 AND spent<=cap-4200",
			"INSERT INTO poc_settlement (id, amount) VALUES ($1, $2)",
			"INSERT INTO poc_win (id) VALUES ($1)",
		}
	}
	return queries{
		"SELECT consumed FROM poc_lease WHERE id=? FOR UPDATE",
		"SELECT spent FROM poc_account WHERE id=? FOR UPDATE",
		"UPDATE poc_lease SET consumed=consumed+? WHERE id=? AND consumed<=cap-4200",
		"UPDATE poc_account SET spent=spent+? WHERE id=? AND spent<=cap-4200",
		"INSERT INTO poc_settlement (id, amount) VALUES (?, ?)",
		"INSERT INTO poc_win (id) VALUES (?)",
	}
}

type observation struct {
	id                                     int
	kind, stage                            string
	err                                    error
	started                                time.Time
	lag, pool, lease, account, held, total time.Duration
}

func operation(db *sql.DB, q queries, atomic bool, kind string, id, key, leaseKey int, target time.Time) (out observation) {
	start := time.Now()
	out.kind, out.id, out.started, out.lag = kind, id, start, start.Sub(target)
	defer func() { out.total = time.Since(start) }()
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	out.stage = "pool"
	conn, err := db.Conn(ctx)
	out.pool = time.Since(start)
	if err != nil {
		out.err = err
		return
	}
	defer conn.Close()
	out.stage = "begin"
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		out.err = err
		return
	}
	defer tx.Rollback()
	if kind == "settlement" {
		out.lease, out.stage, out.err = debit(ctx, tx, atomic, "lease", q.lockLease, q.updateLease, leaseKey)
		if out.err != nil {
			return
		}
		held := time.Now()
		defer func() { out.held = time.Since(held) }()
		if q.updateAccount != "" {
			out.account, out.stage, out.err = debit(ctx, tx, atomic, "account", q.lockAccount, q.updateAccount, key)
			if out.err != nil {
				return
			}
		}
		out.stage = "ledger"
		_, out.err = tx.ExecContext(ctx, q.settle, id, amount)
	} else {
		out.stage = "win_insert"
		_, out.err = tx.ExecContext(ctx, q.win, id)
	}
	if out.err != nil {
		return
	}
	out.stage = "commit"
	out.err = tx.Commit()
	return
}

var exhausted = errors.New("no matching budget")

func debit(ctx context.Context, tx *sql.Tx, atomic bool, name, lock, update string, key int) (time.Duration, string, error) {
	start := time.Now()
	if !atomic {
		var value int64
		if err := tx.QueryRowContext(ctx, lock, key).Scan(&value); err != nil {
			return time.Since(start), name + "_lock", err
		}
	}
	result, err := tx.ExecContext(ctx, update, amount, key)
	elapsed := time.Since(start)
	if err == nil {
		var n int64
		n, err = result.RowsAffected()
		if err == nil && n != 1 {
			err = exhausted
		}
	}
	return elapsed, name + "_update", err
}

func setup(db *sql.DB, driver string, shards, target int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	extra := ""
	if driver == "mysql" {
		extra = " ENGINE=InnoDB"
	}
	for _, ddl := range []string{
		"CREATE TABLE poc_account (id int PRIMARY KEY, spent bigint NOT NULL, cap bigint NOT NULL)",
		"CREATE TABLE poc_lease (id int PRIMARY KEY, consumed bigint NOT NULL, cap bigint NOT NULL)",
		"CREATE TABLE poc_settlement (id int PRIMARY KEY, amount bigint NOT NULL)",
		"CREATE TABLE poc_win (id int PRIMARY KEY)",
	} {
		if _, err := db.ExecContext(ctx, ddl+extra); err != nil {
			return err
		}
	}
	for _, row := range []struct {
		table string
		count int
	}{{"poc_account", accountCount}, {"poc_lease", accountCount * 2 * shards}} {
		values := make([]string, row.count)
		for i := range values {
			cap := target * amount
			if row.table == "poc_lease" {
				cap = ((target + 2*shards - 1) / (2 * shards)) * amount
			}
			values[i] = fmt.Sprintf("(%d,0,%d)", i, cap)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO "+row.table+" VALUES "+strings.Join(values, ",")); err != nil {
			return err
		}
	}
	return nil
}

func prewarm(db *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for range db.Stats().MaxOpenConnections {
		conn, err := db.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		if err := conn.PingContext(ctx); err != nil {
			return err
		}
	}
	return nil
}

func inject(db *sql.DB, q queries, at time.Time, hold time.Duration, account bool) error {
	if hold == 0 {
		return nil
	}
	time.Sleep(time.Until(at))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Hold either the shared account or shard zero of each DSP.
	lock, count := q.lockLease, 2
	if account {
		lock, count = q.lockAccount, 1
	}
	for key := range count {
		var value int64
		if err := tx.QueryRowContext(ctx, lock, key).Scan(&value); err != nil {
			return err
		}
	}
	time.Sleep(hold)
	return tx.Rollback()
}

func p99(values []time.Duration) float64 {
	if len(values) == 0 {
		return 0
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	return float64(values[(99*len(values)+99)/100-1]) / float64(time.Millisecond)
}

func summarize(observations []observation, start, end time.Time) map[string]any {
	var lag, pool, lease, account, held, total []time.Duration
	var errorsByStage = map[string]int{}
	var errorsBySecond = map[int]int{}
	var unexpected, successful, outside int
	var maxPool time.Duration
	for _, out := range observations {
		lag = append(lag, out.lag)
		pool = append(pool, out.pool)
		total = append(total, out.total)
		maxPool = max(maxPool, out.pool)
		if out.lease > 0 {
			lease = append(lease, out.lease)
		}
		if out.account > 0 {
			account = append(account, out.account)
		}
		if out.held > 0 {
			held = append(held, out.held)
		}
		if out.err == nil {
			successful++
		} else {
			errorsByStage[out.stage]++
			errorsBySecond[int(out.started.Sub(start)/time.Second)]++
			if !errors.Is(out.err, context.DeadlineExceeded) && !errors.Is(out.err, context.Canceled) &&
				!strings.Contains(out.err.Error(), "i/o timeout") && !strings.Contains(out.err.Error(), "canceling statement") {
				unexpected++
			}
		}
		if !out.started.Before(end) {
			outside++
		}
	}
	return map[string]any{"attempts": len(observations), "success": successful, "errors_by_stage": errorsByStage, "errors_by_second": errorsBySecond, "unexpected_errors": unexpected,
		"schedule_lag_p99_ms": p99(lag), "pool_p99_ms": p99(pool), "pool_max_ms": float64(maxPool) / float64(time.Millisecond), "lease_query_p99_ms": p99(lease),
		"account_query_p99_ms": p99(account), "lease_held_p99_ms": p99(held), "operation_p99_ms": p99(total), "outside": outside}
}

func reconcile(db *sql.DB, table string, observations []observation) (int, bool, error) {
	rows, err := db.Query("SELECT id FROM " + table)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	committed := make(map[int]bool)
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return 0, false, err
		}
		committed[id] = true
	}
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	unknown, consistent := 0, true
	for _, out := range observations {
		present := committed[out.id]
		delete(committed, out.id)
		switch {
		case out.err == nil && !present:
			consistent = false
		case out.err != nil && present:
			if out.stage == "commit" {
				unknown++
			} else {
				consistent = false
			}
		}
	}
	return unknown, consistent && len(committed) == 0, nil
}

func main() {
	driver := flag.String("driver", "", "mysql or pgx")
	duration := flag.Int("seconds", 20, "window in seconds")
	accounts := flag.Int("accounts", 1, "number of active accounts")
	hold := flag.Duration("hold", 0, "inject a hold on account zero's leases at half window")
	reserved := flag.Int("win-conns", 0, "connections reserved per DSP for wins (0 shares the pool)")
	atomic := flag.Bool("atomic", false, "omit locking reads")
	shards := flag.Int("shards", 1, "leases per instance per account")
	accountHold := flag.Bool("account-hold", false, "hold account instead of leases")
	allocated := flag.Bool("allocated", false, "independent fixed lease budgets")
	flag.Parse()
	if *allocated && (*accounts != 1 || *shards != 4 || !*atomic || *reserved != 4 || *duration*rate%8 != 0) {
		log.Fatal("allocation requires one account, four shards, atomic, 12+4 and whole quotas")
	}
	if *shards != 1 && *shards != 4 {
		log.Fatal("invalid shards")
	}
	if *reserved < 0 || *reserved >= connections {
		log.Fatal("invalid win connection reservation")
	}
	if (*driver != "mysql" && *driver != "pgx") || *duration < 2 || *duration > 60 || *accounts < 1 || *accounts > accountCount || *hold < 0 || *hold > time.Second {
		log.Fatal("invalid experiment parameters")
	}
	dsn, err := io.ReadAll(io.LimitReader(os.Stdin, 8192))
	if err != nil || len(dsn) == 0 {
		log.Fatal("provide disposable database DSN on stdin")
	}
	open := func(size int) *sql.DB {
		db, err := sql.Open(*driver, strings.TrimSpace(string(dsn)))
		if err != nil {
			log.Fatal("open disposable database failed")
		}
		db.SetMaxOpenConns(size)
		db.SetMaxIdleConns(size)
		return db
	}
	admin := open(1)
	defer admin.Close()

	if err := setup(admin, *driver, *shards, *duration*rate); err != nil {
		log.Fatal("fixture initialization failed")
	}
	size := connections - *reserved
	pools := []*sql.DB{open(size), open(size)}
	winPools := pools
	if *reserved > 0 {
		winPools = []*sql.DB{open(*reserved), open(*reserved)}
		pools = append(pools, winPools...)
	}
	for _, db := range pools {
		defer db.Close()
		if err := prewarm(db); err != nil {
			log.Fatal("pool warmup failed")
		}
	}
	q := statements(*driver)
	stop, done := make(chan struct{}), make(chan int, 1)
	if *allocated {
		if err := verifyAllocation(admin, q); err != nil {
			log.Fatal(err)
		}
		q.updateAccount = ""
		go aggregate(pools[0], stop, done)
	}
	start := time.Now().Add(150 * time.Millisecond)
	target := *duration * rate
	result := make(chan observation, 2*target)
	injected := make(chan error, 1)
	go func() {
		injected <- inject(admin, q, start.Add(time.Duration(*duration)*time.Second/2), *hold, *accountHold)
	}()
	for id := range target {
		at := start.Add(time.Duration(id) * time.Second / rate)
		time.Sleep(time.Until(at))
		dsp := id % 2
		key := (id / 2) % *accounts
		leaseKey := (key**shards+(id/(2**accounts))%*shards)*2 + dsp
		go func() { result <- operation(pools[dsp], q, *atomic, "settlement", id, key, leaseKey, at) }()
		go func() { result <- operation(winPools[dsp], q, *atomic, "win", id, key, leaseKey, at) }()
	}
	groups := map[string][]observation{}
	for range 2 * target {
		out := <-result
		groups[out.kind] = append(groups[out.kind], out)
	}
	if err := <-injected; err != nil {
		log.Fatal("lock injection failed")
	}
	batches := 0
	if *allocated {
		close(stop)
		batches = <-done
		if batches < 1 || project(admin) != nil || project(admin) != nil {
			log.Fatal("projection failed")
		}
	}
	var settlements, spend, accountSpend, leaseSpend, wins int
	for _, query := range []struct {
		sql  string
		dest *int
	}{
		{"SELECT COUNT(*) FROM poc_settlement", &settlements}, {"SELECT COALESCE(SUM(amount),0) FROM poc_settlement", &spend},
		{"SELECT COALESCE(SUM(spent),0) FROM poc_account", &accountSpend}, {"SELECT COALESCE(SUM(consumed),0) FROM poc_lease", &leaseSpend}, {"SELECT COUNT(*) FROM poc_win", &wins},
	} {
		if err := admin.QueryRow(query.sql).Scan(query.dest); err != nil {
			log.Fatal("reconciliation query failed")
		}
	}
	end := start.Add(time.Duration(*duration) * time.Second)
	s, w := summarize(groups["settlement"], start, end), summarize(groups["win"], start, end)
	settlementUnknown, settlementMatches, err := reconcile(admin, "poc_settlement", groups["settlement"])
	if err != nil {
		log.Fatal("settlement identity reconciliation failed")
	}
	winUnknown, winMatches, err := reconcile(admin, "poc_win", groups["win"])
	if err != nil {
		log.Fatal("win identity reconciliation failed")
	}
	s["commit_error_but_persisted"] = settlementUnknown
	w["commit_error_but_persisted"] = winUnknown
	waits := []map[string]any{}
	for i, db := range pools {
		role := "shared"
		if *reserved > 0 {
			role = []string{"settlement", "win"}[i/2]
		}
		stat := db.Stats()
		waits = append(waits, map[string]any{"role": role, "instance": i % 2, "limit": stat.MaxOpenConnections, "count": stat.WaitCount, "total_ms": float64(stat.WaitDuration) / float64(time.Millisecond)})
	}
	if err := checkLimits(admin, pools[0], statements(*driver), *atomic); err != nil {
		log.Fatal(err)
	}
	if *allocated {
		if err := probeAllocation(admin, q); err != nil {
			log.Fatal(err)
		}
	}
	output := map[string]any{"allocated": *allocated, "batches": batches, "atomic": *atomic, "shards": *shards, "guards_passed": true, "account_hold": *accountHold, "driver": *driver, "seconds": *duration, "rate_pairs": rate, "accounts": *accounts, "win_reserved": *reserved, "pool_size": connections, "hold_ms": hold.Milliseconds(),
		"settlement": s, "win": w, "pool_waits": waits, "settled_rows": settlements, "win_rows": wins, "spend_micros": spend,
		"ledger_consistent":       spend == amount*settlements && spend == accountSpend && spend == leaseSpend,
		"row_identity_consistent": settlementMatches && winMatches}
	if err := json.NewEncoder(os.Stdout).Encode(output); err != nil {
		log.Fatal(err)
	}
}

// Negative IDs isolate post-window probes from measured rows.
func checkLimits(admin, db *sql.DB, q queries, atomic bool) error {
	for _, stmt := range []string{
		"INSERT INTO poc_account VALUES (-1,0,8400)",
		"INSERT INTO poc_lease VALUES (-1,0,12600),(-2,0,0)",
	} {
		if _, err := admin.Exec(stmt); err != nil {
			return err
		}
	}
	run := func(id, lease int) observation {
		return operation(db, q, atomic, "settlement", id, -1, lease, time.Now())
	}
	if out := run(-1, -2); out.err != exhausted || out.stage != "lease_update" {
		return errors.New("lease guard failed")
	}
	if run(-1, -1).err != nil {
		return errors.New("initial debit failed")
	}
	if out := run(-1, -1); out.err == nil || out.stage != "ledger" {
		return errors.New("duplicate guard failed")
	}
	results := make(chan observation, 2)
	for _, id := range []int{-2, -3} {
		go func() { results <- run(id, -1) }()
	}
	successes := 0
	for range 2 {
		out := <-results
		if out.err == nil {
			successes++
		} else if out.err != exhausted || out.stage != "account_update" {
			return errors.New("account guard failed")
		}
	}
	var ok bool
	err := admin.QueryRow(`SELECT
 (SELECT COUNT(*) FROM poc_settlement WHERE id<0)=2 AND
 (SELECT spent FROM poc_account WHERE id=-1)=8400 AND
 (SELECT consumed FROM poc_lease WHERE id=-1)=8400 AND
 NOT EXISTS(SELECT 1 FROM poc_account WHERE spent>cap) AND
 NOT EXISTS(SELECT 1 FROM poc_lease WHERE consumed>cap)`).Scan(&ok)
	if err != nil || !ok || successes != 1 {
		return errors.New("guard reconciliation failed")
	}
	return nil
}
