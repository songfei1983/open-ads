// Package audience authenticates short-lived, tenant-scoped OpenRTB envelopes.
package audience

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const Header = "X-OpenAds-Audience"

var validSegment = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$")

func Valid(id string) bool { return validSegment.MatchString(id) }

func Sign(key, tenant string, body []byte, now time.Time) string {
	if len(key) < 32 || tenant == "" {
		return ""
	}
	stamp := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("openads-dmp/v1\n" + strings.ToLower(strings.ReplaceAll(tenant, "-", "")) + "\n" + stamp + "\n"))
	mac.Write(body)
	return stamp + "." + hex.EncodeToString(mac.Sum(nil))
}

func Verify(key, tenant string, body []byte, header string, now time.Time) bool {
	stamp, _, ok := strings.Cut(header, ".")
	if !ok {
		return false
	}
	sec, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || sec < now.Unix()-5 || sec > now.Unix()+5 {
		return false
	}
	return hmac.Equal([]byte(header), []byte(Sign(key, tenant, body, time.Unix(sec, 0))))
}
