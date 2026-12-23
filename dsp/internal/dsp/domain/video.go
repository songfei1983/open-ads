package domain

import (
	"crypto/sha256"
	"fmt"
	"net/url"

	"github.com/songfei1983/open-ads/identity/vast"
)

// VideoCreative links a VAST document to a published line item.
type VideoCreative struct {
	Version          uint64 `json:"version"`
	PublishedVersion uint64 `json:"published_version"`
	PublishStatus    string `json:"publish_status"`
	ID               string `json:"id"`
	LineItemID       string `json:"line_item_id"`
	Title            string `json:"title"`
	MediaURL         string `json:"media_url"`
	ImpressionURL    string `json:"impression_url"`
	ClickURL         string `json:"click_url"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	Duration         int    `json:"duration_seconds"`
}

func (c VideoCreative) Document() ([]byte, error) {
	return vast.Marshal(vast.Creative{ID: c.ID, Title: c.Title, MediaURL: c.MediaURL, ImpressionURL: c.ImpressionURL, ClickURL: c.ClickURL, Width: c.Width, Height: c.Height, DurationSeconds: c.Duration, MIME: "video/mp4"})
}

// Metadata identifies the exact VAST document published in the creative registry.
func (c VideoCreative) Metadata(tenant string) (AssetMeta, error) {
	b, err := c.Document()
	if err != nil {
		return AssetMeta{}, err
	}
	u, err := url.Parse(c.ClickURL)
	if err != nil || u.Hostname() == "" {
		return AssetMeta{}, fmt.Errorf("video click URL required")
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(b))
	return AssetMeta{MIMEType: "video/mp4", SizeKB: 1, Hash: sum, Host: u.Hostname(), AssetRef: "as:" + tenant + ":" + sum, Width: c.Width, Height: c.Height, LandingURL: c.ClickURL}, nil
}
