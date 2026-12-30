//go:build qualitylive && inventorylive

package control

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

func TestTicketLostResponse(t *testing.T) {
	if mode := os.Getenv("OA_TICKET_CHILD"); mode != "" {
		ticketChild(t, mode)
		return
	}
	p := seedReview(t, 66)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	child := func(mode string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, bin, "-test.run=^TestTicketLostResponse$")
		cmd.Env = append(os.Environ(), "OA_TICKET_CHILD="+mode)
		return cmd
	}
	killAfterCommit(t, child("writer"))
	p.checkRows(t, 1)
	// Any blind insert would fail even if its values were identical.
	inventorySQL(t, p.supply, "CREATE TRIGGER forbid_resend BEFORE INSERT ON synthetic_ticket_action FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='resend'")
	for _, mode := range []string{"reader", "revoked"} {
		if mode == "revoked" {
			inventorySQL(t, p.iam, "UPDATE synthetic_ticket_grant SET revoked_at=UTC_TIMESTAMP(6) WHERE tenant_id=?", p.a[:])
		}
		out, err := child(mode).CombinedOutput()
		if err != nil {
			t.Fatal(mode, err, string(out))
		}
		p.checkRows(t, 1)
		t.Log("new process", mode, "version=2 actions=1")
	}
	inventorySQL(t, p.supply, "DROP TRIGGER forbid_resend")
}

func killAfterCommit(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, readErr := bufio.NewReader(stdout).ReadString('\n')
	killErr := cmd.Process.Kill()
	waitErr := cmd.Wait()
	var exit *exec.ExitError
	if readErr != nil || line != "committed\n" || killErr != nil || !errors.As(waitErr, &exit) || exit.ExitCode() != -1 {
		t.Fatal("missing commit barrier or kill", readErr, line, killErr, waitErr)
	}
	t.Log("writer terminated after database commit before business reply", waitErr)
}

func ticketChild(t *testing.T, mode string) {
	t.Helper()
	p := &reviewProbe{inventoryProbe: &inventoryProbe{
		iam: inventoryDB(t, "RBAC_LIVE_ADDR", "iam"), supply: inventoryDB(t, "RBAC_SUPPLY_ADDR", "ssp_db"), demand: inventoryDB(t, "RBAC_DEMAND_ADDR", "dsp_db"), a: rbac.ID{15: 66}},
		id: quality.Ref{51}, cmd: quality.Transition{Version: 1, To: quality.Decided, Result: quality.Block, Key: quality.Ref{1}, Evidence: quality.Ref{2}}}
	p.access = p.reviewer(t, 30, 30, 1)
	switch mode {
	case "writer":
		if err := <-p.write(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		// Test control channel only. There is no application receipt on this pipe.
		fmt.Println("committed")
		<-time.After(30 * time.Second)
		t.Fatal("writer not killed")
	case "reader":
		for range 2 {
			v, err := quality.LookupTicketReceipt(t.Context(), p.access, parentID, p.id, p.cmd)
			if err != nil || v != 2 {
				t.Fatal(v, err)
			}
		}
		if err := <-p.write(t.Context(), 1); err != nil {
			t.Fatal("exact replay", err)
		}
	case "revoked":
		p.deniedReceipt(t, p.access, p.id, p.cmd)
		if err := <-p.write(t.Context(), 1); !errors.Is(err, rbac.ErrHidden) {
			t.Fatal(err)
		}
	default:
		t.Fatal("unexpected child mode")
	}
}
