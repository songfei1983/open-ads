//go:build consentlive && reportlive

package consent

import (
	"context"
	"github.com/songfei1983/open-ads/identity"
	"time"
)

// One exact, immutable order batch per dedicated synthetic subject.
func (a *Synthetic) GrantReport(ctx context.Context, s identity.ConsentScope) error {
	if s.Purpose != "attribution" || s.Recipient != "dsp-report" || s.Provider != "synthetic" || s.Region != "test" {
		return ErrDenied
	}
	return a.provision(ctx, s, a.authority.now().Add(time.Minute))
}

func (a *Synthetic) SendReport(ctx context.Context, s identity.ConsentScope, send func() error) error {
	if s.Purpose != "attribution" || s.Recipient != "dsp-report" || send == nil {
		return ErrDenied
	}
	d, sig, err := a.Issue(ctx, s)
	if err != nil {
		return ErrDenied
	}
	u, err := a.Admit(ctx, s, d, sig)
	if err != nil {
		return ErrDenied
	}
	if err = a.Finalize(ctx, u); err != nil {
		return err
	}
	if err = a.transition(ctx, u, true); err != nil {
		return err
	}
	if send() != nil {
		return ErrPending
	}
	return a.finish(ctx, s, "sending", "delivered")
}
