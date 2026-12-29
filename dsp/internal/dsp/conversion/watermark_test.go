//go:build projectionlive && financeprojection

package conversion

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/watermark"
)

func checkCut(t *testing.T, s, d watermark.Reader, id string, expected uint64) {
	t.Helper()
	cut, status := watermark.Read(t.Context(), s, d, id)
	if expected == 0 {
		if status != watermark.Pending || cut != (watermark.Cut{}) {
			t.Fatal("unconfirmed prefix released", status)
		}
		return
	}
	if status != watermark.Confirmed || cut.Tenant != id || cut.Supply != 1 || cut.Demand != expected {
		t.Fatal("wrong source cut", status, cut.Supply, cut.Demand)
	}
	w := watermark.Window{Cut: cut, Click: time.Unix(1, 0).UTC(), AsOf: time.Unix(1, 0).UTC().Add(7 * 24 * time.Hour)}
	if w.Check(cut, true) != watermark.Pending || w.Check(cut, false) != watermark.Unknown {
		t.Fatal("missing time seal")
	}
}

func checkHole(t *testing.T, s, d *sql.DB, id string) {
	t.Helper()
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	})
	if _, err := tx.ExecContext(t.Context(), "UPDATE synthetic_event_outbox SET seq=0 WHERE tenant_id=UNHEX(?) AND seq=2", id); err != nil {
		t.Fatal(err)
	}
	checkCut(t, s, tx, id, 0)
	if _, err := tx.ExecContext(t.Context(), `UPDATE synthetic_event_outbox SET seq=2,payload=JSON_SET(payload,'$.schema_version',2),digest=UNHEX(SHA2(payload,256)) WHERE tenant_id=UNHEX(?) AND seq=0`, id); err != nil {
		t.Fatal(err)
	}
	checkCut(t, s, tx, id, 0)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkCut(t, s, d, id, 3)
	t.Log("continuous cut ssp=1 dsp=3 hole blocked rollback verified")
}
