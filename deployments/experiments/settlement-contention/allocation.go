package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// One fixed allocation epoch. The lease counters are authoritative.
// A monotone projection is safe only for this append-only workload.
func project(db *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := db.ExecContext(ctx, `UPDATE poc_account SET spent=GREATEST(spent,
 (SELECT COALESCE(SUM(consumed),0) FROM poc_lease WHERE id BETWEEN 0 AND 7)) WHERE id=0`)
	return err
}

func aggregate(db *sql.DB, stop <-chan struct{}, done chan<- int) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	n := 0
	for {
		select {
		case <-stop:
			done <- n
			return
		case <-tick.C:
			if project(db) != nil {
				done <- -1
				return
			}
			n++
		}
	}
}

func verifyAllocation(db *sql.DB, q queries) error {
	var ok bool
	if err := db.QueryRow(`SELECT (SELECT SUM(cap) FROM poc_lease WHERE id BETWEEN 0 AND 7)=(SELECT cap FROM poc_account WHERE id=0)`).Scan(&ok); err != nil || !ok {
		return errors.New("allocation cap mismatch")
	}
	return nil
}

func probeAllocation(db *sql.DB, q queries) error {
	if _, err := db.Exec("INSERT INTO poc_lease VALUES(-3,0,12600)"); err != nil {
		return err
	}
	run := func(id int) observation { return operation(db, q, true, "settlement", id, 0, -3, time.Now()) }
	if run(-4).err != nil {
		return errors.New("debit failed")
	}
	if o := run(-4); o.err == nil || o.stage != "ledger" {
		return errors.New("duplicate accepted")
	}
	// Close the lease under the same row lock as the debit, returning only unused funds.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var unused int
	if err = tx.QueryRow("SELECT cap-consumed FROM poc_lease WHERE id=-3 FOR UPDATE").Scan(&unused); err != nil || unused != 8400 {
		return errors.New("reclaim mismatch")
	}
	if _, err = tx.Exec("UPDATE poc_lease SET cap=consumed WHERE id=-3"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if run(-5).err != exhausted {
		return errors.New("closed lease accepted")
	}
	return nil
}
