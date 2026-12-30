//go:build qualitylive && consentlive

package identity

import (
	"crypto/sha256"
	"fmt"
	"time"
)

// BrandFrame is independently assembled at each end. Only its commitment
// crosses the synthetic SSP-to-DMP boundary. It confers no permission.
type BrandFrame struct {
	Tenant, Auction, Imp, Property, Advertiser [16]byte
	Content, Classification, Supply, Policy    uint64
	Until                                      time.Time
	Outcome                                    string
}

func (f BrandFrame) Digest() string {
	v := fmt.Sprintf("open-ads/brand/frame/v1/%x/%x/%x/%x/%x/%d/%d/%d/%d/%d/%s", f.Tenant, f.Auction, f.Imp, f.Property, f.Advertiser, f.Content, f.Classification, f.Supply, f.Policy, f.Until.UTC().UnixMicro(), f.Outcome)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(v)))
}
