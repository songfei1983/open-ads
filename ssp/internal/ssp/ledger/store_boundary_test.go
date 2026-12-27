package ledger

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPayableBoundariesBeforeTransaction(t *testing.T) {
	const id = "018f7a3b2c9d7e1fa3b4c5d6e7f89010"
	db, err := sql.Open("mysql", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := NewStore(db, id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name   string
		change func(*Impression)
		reason string
	}{
		{"zero", func(i *Impression) { i.AmountMicros = 0 }, "amount"},
		{"negative", func(i *Impression) { i.AmountMicros = -1 }, "amount"},
		{"currency", func(i *Impression) { i.Currency = "US" }, "currency"},
		{"placement", func(i *Impression) { i.PlacementID = "bad" }, "identifiers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := Impression{PublisherID: id, PropertyID: id, PlacementID: id, AmountMicros: 1, Currency: "USD"}
			tc.change(&i)
			if got, err := s.RecordImpression(ctx, i); got != (ImpressionResult{}) || err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("booking = %+v, %v, want rejection for %s", got, err, tc.reason)
			}
		})
	}
	i := Impression{PublisherID: id, PropertyID: id, PlacementID: id, AmountMicros: 1, Currency: "USD"}
	if got, err := s.RecordImpression(ctx, i); got != (ImpressionResult{}) || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled booking = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		input Reversal
		want  error
	}{
		{Reversal{EntryID: id}, ErrReversalRejected},
		{Reversal{EntryID: "bad", AmountMicros: 1}, ErrReversalRejected},
		{Reversal{EntryID: id, AmountMicros: 1}, context.Canceled},
	} {
		if got, err := s.AppendPayableReversal(ctx, tc.input); got != "" || !errors.Is(err, tc.want) {
			t.Errorf("reversal %+v = %q, %v, want %v", tc.input, got, err, tc.want)
		}
	}
	checkExportWindow(t, ctx, s)
}

func checkExportWindow(t *testing.T, ctx context.Context, s *Store) {
	t.Helper()
	from := time.Now().UTC()
	const limit = 400 * 24 * time.Hour
	for _, tc := range []struct {
		window time.Duration
		want   error
	}{
		{-time.Nanosecond, ErrExportRange}, {limit, context.Canceled}, {limit + time.Nanosecond, ErrExportRange},
	} {
		if _, err := s.ExportPayable(ctx, from, from.Add(tc.window)); !errors.Is(err, tc.want) {
			t.Errorf("window %v = %v, want %v", tc.window, err, tc.want)
		}
	}
}
