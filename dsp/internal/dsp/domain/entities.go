package domain

import (
	"fmt"
	"strings"
	"time"
)

// Campaign represents a high‑level advertising campaign configuration.
// Only a minimal set of fields is defined for the current iteration.
type Campaign struct {
	ID          string   // unique identifier, e.g. UUID
	Name        string   // human‑readable name
	LineItemIDs []string // identifiers of associated line items
	Active      bool
	StartsAt    time.Time
	EndsAt      *time.Time
	// Additional fields such as budget, targeting, etc. will be added later.
}

// LineItem represents a specific ad placement configuration under a campaign.
type LineItem struct {
	PaceDaily                        bool     `json:",omitempty"`
	ID                               string   // unique identifier
	CampaignID                       string   // parent campaign identifier
	CreativeIDs                      []string // creatives that can be served
	Active                           bool
	SiteDomain                       string
	SitePage                         string
	BannerWidth                      int
	BannerHeight                     int
	SiteDomains                      []string
	IncludeSegments, ExcludeSegments []string
	PagePathPrefixes                 []string
	BannerSizes                      []BannerSize
	BidCPMMicros                     int64
	Currency                         string
	// BudgetScopes lists the required periods. Legacy published configurations
	// omit it and require both daily and lifetime, as their API validation does.
	BudgetScopes         []string
	DailyBudgetMicros    int64
	LifetimeBudgetMicros int64
	StartsAt             *time.Time
	EndsAt               *time.Time
}

// BannerSize is a supported contextual placement dimension.
type BannerSize struct {
	Width  int
	Height int
}

// Creative holds static creative asset metadata.
type Creative struct {
	ID        string // unique identifier
	AssetMeta AssetMeta
	Active    bool
	// Future fields: markup, click URL, etc.
}

// AssetMeta describes static asset properties used for whitelist validation.
type AssetMeta struct {
	MIMEType   string // e.g. "image/png"
	SizeKB     int    // size in kilobytes
	Hash       string // SHA-256 hex of the immutable asset bytes
	Host       string // allowed landing host for click-through URLs
	AssetRef   string // content-addressed DSP reference shared with the SSP
	Width      int    // decoded asset width in pixels
	Height     int    // decoded asset height in pixels
	LandingURL string // allowlisted landing page for the click
}

// WhiteListEntry defines a simple whitelist rule for asset delivery.
type WhiteListEntry struct {
	Host string // allowed host pattern
	MIME string // allowed MIME type pattern
	// In a full implementation, this could include regexes or more complex rules.
}

// ValidateVersion ensures the provided version string is non‑empty and follows a simple pattern.
func ValidateVersion(v string) error {
	if v == "" {
		return fmt.Errorf("version string cannot be empty")
	}
	// Basic sanity check: must contain at least one dot (e.g. "1.0").
	if !strings.Contains(v, ".") {
		return fmt.Errorf("invalid version format: %s", v)
	}
	return nil
}
