package main

import (
	"context"
	"database/sql"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"testing"
	"time"
)

type noticeProbe struct{ wins, settles int }

func (p *noticeProbe) RecordWinNotice(context.Context, lease.WinNotice) error { p.wins++; return nil }
func (p *noticeProbe) SettleReservation(context.Context, lease.SettlementParams) error {
	p.settles++
	return nil
}

func TestIsolatedNotices(t *testing.T) {
	primary, win := new(noticeProbe), new(noticeProbe)
	store := isolatedNotices{primary, win}
	if err := store.RecordWinNotice(t.Context(), lease.WinNotice{}); err != nil {
		t.Fatal(err)
	}
	if err := store.SettleReservation(t.Context(), lease.SettlementParams{}); err != nil {
		t.Fatal(err)
	}
	if primary.wins != 0 || primary.settles != 1 || win.wins != 1 || win.settles != 0 {
		t.Fatal("misrouted notices")
	}
	s := combinedStats(sql.DBStats{MaxOpenConnections: 12, WaitCount: 2}, sql.DBStats{MaxOpenConnections: 4, WaitCount: 3, WaitDuration: time.Second})
	if s.MaxOpenConnections != 16 || s.WaitCount != 5 || s.WaitDuration != time.Second {
		t.Fatal(s)
	}
}
