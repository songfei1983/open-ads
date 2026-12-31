//go:build frequencylive

package frequency

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func liveDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("FREQUENCY_DSN")
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.DBName != "frequency_live" || cfg.Net != "tcp" || len(cfg.Addr) < 10 || cfg.Addr[:10] != "127.0.0.1:" {
		t.Fatal("isolated frequency_live DSN required")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}
func execLive(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}
func seed(t *testing.T, db *sql.DB, n byte) Request {
	t.Helper()
	r := request()
	rand.Read(r.Tenant[:])
	r.Tenant[0] = n
	r.Skew = time.Second
	b, err := json.Marshal(r.Limits)
	if err != nil {
		t.Fatal(err)
	}
	hash := configHash(r)
	execLive(t, db, "INSERT INTO fc_guard(tenant,subject_ref,gen,policy_ver,config_hash,limits_json) VALUES(?,?,?,?,?,?)", r.Tenant[:], r.Subject[:], r.Generation, r.PolicyVersion, hash[:], b)
	return r
}
func opportunity(r Request, i byte) Request {
	r.Opportunity[0] = i
	r.Bid.Bid[0] = i
	return r
}
func countRows(t *testing.T, db *sql.DB, r Request, holds, allocations int) {
	t.Helper()
	var h, a int
	err := db.QueryRowContext(t.Context(), `SELECT COUNT(*),(SELECT COUNT(*) FROM fc_allocation WHERE tenant=?) FROM fc_hold WHERE tenant=?`, r.Tenant[:], r.Tenant[:]).Scan(&h, &a)
	if err != nil || h != holds || a != allocations {
		t.Fatalf("counts %d/%d err=%v", h, a, err)
	}
}
func TestConcurrentHolds(t *testing.T) {
	dbs := []*sql.DB{liveDB(t), liveDB(t)}
	r := seed(t, dbs[0], 1)
	start := make(chan struct{})
	results := make(chan error, 20)
	for i := range 20 {
		go func() {
			<-start
			_, err := reserve(t.Context(), dbs[i%2], opportunity(r, byte(i+1)), r.Earliest)
			results <- err
		}()
	}
	close(start)
	won := 0
	for range 20 {
		err := <-results
		if err == nil {
			won++
		} else if !errors.Is(err, errCapacity) {
			t.Error(err)
		}
	}
	if won != 3 {
		t.Fatalf("accepted %d", won)
	}
	countRows(t, dbs[0], r, 3, 18)
	t.Log("two pools, 20 attempts, 3 held, 17 denied, 18 allocations")
}
func TestReceiptAndExpiry(t *testing.T) {
	db := liveDB(t)
	r := seed(t, db, 2)
	ctx := t.Context()
	id, err := reserve(ctx, db, r, r.Earliest)
	if err != nil {
		t.Fatal(err)
	}
	again, err := reserve(ctx, liveDB(t), r, r.Earliest.Add(time.Second))
	if err != nil || again != id {
		t.Fatal("replay", err)
	}
	bad := r
	bad.Bid.Bid[0]++
	if _, err = reserve(ctx, db, bad, r.Earliest); !errors.Is(err, ErrPlan) {
		t.Fatal("conflict", err)
	}
	later := opportunity(r, 12)
	later.Earliest = r.Deadline.Add(2 * time.Minute)
	later.Deadline = later.Earliest.Add(time.Minute)
	if _, err = reserve(ctx, db, later, later.Earliest); !errors.Is(err, errCapacity) {
		t.Fatal("unknown allowed", err)
	}
	var phase string
	if err = db.QueryRowContext(ctx, "SELECT phase FROM fc_hold WHERE tenant=?", r.Tenant[:]).Scan(&phase); err != nil || phase != "expired_pending" {
		t.Fatal(phase, err)
	}
	countRows(t, db, r, 1, 6)
}
func TestRollbackAndVersion(t *testing.T) {
	db := liveDB(t)
	r := seed(t, db, 3)
	ctx := t.Context()
	execLive(t, db, `CREATE TRIGGER fail_last BEFORE INSERT ON fc_allocation FOR EACH ROW BEGIN IF NEW.lvl=3 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='allocation fault'; END IF; END`)
	_, err := reserve(ctx, db, r, r.Earliest)
	execLive(t, db, "DROP TRIGGER fail_last")
	var fault *mysql.MySQLError
	if !errors.As(err, &fault) || fault.Number != 1644 {
		t.Fatal(err)
	}
	countRows(t, db, r, 0, 0)
	for i := range 3 {
		if _, err = reserve(ctx, db, opportunity(r, byte(i+1)), r.Earliest); err != nil {
			t.Fatal(err)
		}
	}
	execLive(t, db, "UPDATE fc_guard SET gen=gen+1,policy_ver=policy_ver+1 WHERE tenant=?", r.Tenant[:])
	if _, err = reserve(ctx, db, opportunity(r, 4), r.Earliest); !errors.Is(err, ErrPlan) {
		t.Fatal("stale", err)
	}
	r.Generation++
	r.PolicyVersion++
	if _, err = reserve(ctx, db, opportunity(r, 4), r.Earliest); !errors.Is(err, errCapacity) {
		t.Fatal("reset", err)
	}
	countRows(t, db, r, 3, 18)
}

func TestFactUniquenessAndGuard(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	r := seed(t, db, 4)
	wrong := r
	wrong.Tenant[0]++
	if _, err := reserve(ctx, db, wrong, r.Earliest); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("missing guard", err)
	}
	if _, err := reserve(ctx, db, r, time.Time{}); !errors.Is(err, ErrPlan) {
		t.Fatal("missing clock", err)
	}
	if _, err := reserve(ctx, db, r, r.Deadline); !errors.Is(err, ErrPlan) {
		t.Fatal("late creation", err)
	}
	for _, i := range []byte{1, 2} {
		if _, err := reserve(ctx, db, opportunity(r, i), r.Earliest); err != nil {
			t.Fatal(err)
		}
	}
	const fact = `INSERT INTO fc_fact(tenant,event_id,opportunity,kind,source_digest,fact_at) VALUES(?,?,?,'accepted',?,?)`
	event, first, second, digest := ID{9}, ID{1}, ID{2}, [32]byte{8}
	execLive(t, db, fact, r.Tenant[:], event[:], first[:], digest[:], r.Earliest.UnixNano())
	_, err := db.ExecContext(ctx, fact, r.Tenant[:], event[:], second[:], digest[:], r.Earliest.UnixNano())
	var dup *mysql.MySQLError
	if !errors.As(err, &dup) || dup.Number != 1062 {
		t.Fatal("cross-hold event", err)
	}
	execLive(t, db, "UPDATE fc_guard SET frozen=1 WHERE tenant=?", r.Tenant[:])
	if _, err = reserve(ctx, db, opportunity(r, 3), r.Earliest); !errors.Is(err, ErrPlan) {
		t.Fatal("freeze bypass", err)
	}
	countRows(t, db, r, 2, 12)
}
