// Package vast builds inline VAST responses for progressive video ads.
package vast

import (
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
)

type Creative struct {
	ID              string
	Title           string
	MediaURL        string
	MIME            string
	Width, Height   int
	DurationSeconds int
	ImpressionURL   string
	ClickURL        string
}

type document struct {
	XMLName xml.Name `xml:"VAST"`
	Version string   `xml:"version,attr"`
	Ad      ad       `xml:"Ad"`
}
type ad struct {
	ID     string `xml:"id,attr"`
	Inline inline `xml:"InLine"`
}
type inline struct {
	System     string       `xml:"AdSystem"`
	Title      string       `xml:"AdTitle"`
	Impression string       `xml:"Impression"`
	Creatives  creativeList `xml:"Creatives"`
}
type creativeList struct {
	Creative linearCreative `xml:"Creative"`
}
type linearCreative struct {
	ID     string `xml:"id,attr"`
	Linear linear `xml:"Linear"`
}
type linear struct {
	Duration string     `xml:"Duration"`
	Files    mediaFiles `xml:"MediaFiles"`
	Clicks   *clicks    `xml:"VideoClicks,omitempty"`
}
type mediaFiles struct {
	File mediaFile `xml:"MediaFile"`
}
type mediaFile struct {
	Delivery string `xml:"delivery,attr"`
	Type     string `xml:"type,attr"`
	Width    int    `xml:"width,attr"`
	Height   int    `xml:"height,attr"`
	URL      string `xml:",chardata"`
}
type clicks struct {
	URL string `xml:"ClickThrough"`
}

func validURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// Marshal returns a VAST 4.2 inline linear response.
func Marshal(c Creative) ([]byte, error) {
	if c.ID == "" || c.Title == "" || c.Width <= 0 || c.Height <= 0 || c.DurationSeconds <= 0 || c.DurationSeconds >= 86400 || c.MIME == "" || !validURL(c.MediaURL) || !validURL(c.ImpressionURL) || (c.ClickURL != "" && !validURL(c.ClickURL)) {
		return nil, errors.New("invalid video creative")
	}
	d := c.DurationSeconds
	duration := fmt.Sprintf("%02d:%02d:%02d", d/3600, d/60%60, d%60)
	l := linear{Duration: duration, Files: mediaFiles{File: mediaFile{Delivery: "progressive", Type: c.MIME, Width: c.Width, Height: c.Height, URL: c.MediaURL}}}
	if c.ClickURL != "" {
		l.Clicks = &clicks{URL: c.ClickURL}
	}
	doc := document{Version: "4.2", Ad: ad{ID: c.ID, Inline: inline{System: "Open Ads", Title: c.Title, Impression: c.ImpressionURL, Creatives: creativeList{Creative: linearCreative{ID: c.ID, Linear: l}}}}}
	b, err := xml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), b...), nil
}
