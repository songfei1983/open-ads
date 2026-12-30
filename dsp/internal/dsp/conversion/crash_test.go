//go:build projectionlive && financeprojection

package conversion

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// The proxy signals only after reading the complete successful INSERT response.
// Keep the real consumer blocked inside Step until the parent kills this process.
func TestRefundConsumerProcess(t *testing.T) {
	id := os.Getenv("JOINT_CHILD_TENANT")
	if id == "" {
		return
	}
	db := jointDB(t, "RBAC_DEMAND_ADDR", "dsp_db")
	refundProxy(t, db, id, func() {
		if _, err := os.Stdout.Write([]byte("!")); err != nil {
			t.Error(err)
			return
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Error(err)
		}
	})
	t.Fatal("consumer returned before SIGKILL")
}

func killRefundConsumer(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRefundConsumerProcess$")
	cmd.Env = append(os.Environ(), "JOINT_CHILD_TENANT="+id)
	cmd.Stderr = os.Stderr
	reader, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	_, err = cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	// Wait closes the parent side of the stdin pipe.
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			if err := cmd.Wait(); err != nil {
				t.Log(err)
			}
		}
	}()
	var signal [1]byte
	if _, err := io.ReadFull(reader, signal[:]); err != nil || signal[0] != '!' {
		t.Fatal("missing remote commit signal", err)
	}
	verifyWindow(t, db, id, 1)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if !errors.As(cmd.Wait(), &exit) || ctx.Err() != nil || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatal("missing SIGKILL confirmation")
	}
	verifyWindow(t, db, id, 1)
	t.Logf("consumer pid=%d SIGKILL confirmed after remote insert", cmd.Process.Pid)
}

func verifyWindow(t *testing.T, db *sql.DB, id string, ack int) {
	t.Helper()
	scalar(t, db, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", id, ack)
	scalar(t, db, "SELECT count(*) FROM synthetic_event_outbox WHERE tenant_id=UNHEX(?) AND state='acked'", id, ack)
	scalar(t, db, "SELECT count(*) FROM synthetic_event_outbox WHERE tenant_id=UNHEX(?) AND seq=2 AND state='pending'", id, 2-ack)
	var event string
	if err := db.QueryRowContext(t.Context(), "SELECT LOWER(HEX(event_id)) FROM synthetic_event_outbox WHERE tenant_id=UNHEX(?) AND seq=2", id).Scan(&event); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"synthetic_raw", "synthetic_events"} {
		if queryCH(t, "SELECT count(),countIf(source='dsp' AND event_id='"+event+"' AND JSONExtractInt(payload,'amount_micros')=-400) FROM "+table+" WHERE tenant='"+id+"'") != "3\t1" {
			t.Fatal("physical or logical mismatch", table)
		}
	}
	t.Logf("ack=%d physical=3 logical=3 refund=1", ack)
}
