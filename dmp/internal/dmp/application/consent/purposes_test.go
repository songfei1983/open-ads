//go:build consentlive

package consent

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"

	"github.com/songfei1983/open-ads/identity"
)

// Keep assertions out of the HTTP goroutine's FailNow path. The real, still
// active lookup serves as a positive control for every denied use.
func checkReceiptPurposes(ctx context.Context, out *Outbound) error {
	d, sig, err := out.a.Issue(ctx, *out.lookup)
	if err != nil {
		return err
	}
	for _, dst := range []*Outbound{out, out.next} {
		id := hex.EncodeToString(ticket(*dst.lookup))
		if err := checkReceiptGET(ctx, dst, id, ""); err != nil {
			return err
		}
		for _, purpose := range []string{"frequency", "measurement", "attribution", "training", "export"} {
			s := *dst.lookup
			s.Purpose = purpose
			claims, signature, err := dst.a.Issue(ctx, s)
			if err == nil || signature != nil || claims != (identity.ConsentDecision{}) {
				return errors.New("inactive purpose issued")
			}
			if _, err := dst.a.Admit(ctx, s, d, sig); err == nil || dst.Reconcile(ctx, s) == nil {
				return errors.New("repurposed grant or receipt")
			}
			if err := checkReceiptGET(ctx, dst, id, purpose); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkReceiptGET(ctx context.Context, dst *Outbound, id, purpose string) error {
	path, status, header := dst.base+id, http.StatusNoContent, id
	if purpose != "" {
		path += "?purpose=" + purpose
		status = http.StatusForbidden
		header = ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	res, err := dst.client.Do(req)
	if err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 1))
	if res.Body.Close() != nil || err != nil || len(body) != 0 || res.StatusCode != status || res.Header.Get("X-Receipt-ID") != header {
		return errors.New("unexpected receipt response")
	}
	return nil
}
