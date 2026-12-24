package vast

import (
	"encoding/xml"
	"testing"
)

func TestMarshal(t *testing.T) {
	c := Creative{ID: "v1", Title: "A & B", MediaURL: "https://example.com/video.mp4", MIME: "video/mp4", Width: 640, Height: 360, DurationSeconds: 30, ImpressionURL: "https://example.com/imp?a=1&b=2"}
	b, err := Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var doc document
	if err := xml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != "4.2" || doc.Ad.Inline.Title != c.Title || doc.Ad.Inline.Creatives.Creative.Linear.Duration != "00:00:30" || doc.Ad.Inline.Impression != c.ImpressionURL {
		t.Fatalf("unexpected VAST: %s", b)
	}
	c.DurationSeconds = 0
	if _, err := Marshal(c); err == nil {
		t.Fatal("expected invalid duration")
	}
}
