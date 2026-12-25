// Package requestauth implements the OpenAds v1 request signature shared by
// inbound Supply requests and outbound DSP notification/bid requests.
package requestauth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	HeaderTimestamp = "X-OpenAds-Timestamp"
	HeaderNonce     = "X-OpenAds-Nonce"
	HeaderSignature = "X-OpenAds-Signature"
	HeaderSeatID    = "X-OpenAds-Seat-ID"

	signaturePrefix = "v1="
	nonceBytes      = 16
)

var (
	ErrMissingHeaders = errors.New("request signature headers are missing")
	ErrMalformed      = errors.New("request signature is malformed")
	ErrTimestamp      = errors.New("request timestamp is outside the allowed window")
	ErrSignature      = errors.New("request signature does not match")
)

// HasAnySignature reports whether a request carries any v1 signature header.
// Callers use it to reject partially supplied signature sets rather than
// silently treating them as unsigned legacy traffic.
func HasAnySignature(r *http.Request) bool {
	return r.Header.Get(HeaderTimestamp) != "" || r.Header.Get(HeaderNonce) != "" || r.Header.Get(HeaderSignature) != ""
}

// Sign computes the v1 HMAC. The canonical string is deliberately built only
// from authenticated fields: version, unix timestamp, nonce, method, lowercase
// Host, request URI (path+query), and the hex SHA-256 of the exact body.
func Sign(secret []byte, method, host, requestURI string, timestamp int64, nonce string, body []byte) string {
	digest := sha256.Sum256(body)
	canonical := strings.Join([]string{
		"v1",
		strconv.FormatInt(timestamp, 10),
		nonce,
		strings.ToUpper(method),
		strings.ToLower(host),
		requestURI,
		hex.EncodeToString(digest[:]),
	}, "\n")
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(canonical))
	return signaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

// SignRequest adds a fresh timestamp, nonce and signature to an outgoing
// request. Callers must invoke it again for every retry so a verifying peer
// never sees a reused nonce.
func SignRequest(request *http.Request, body, secret []byte, now time.Time) error {
	if len(secret) == 0 {
		return nil
	}
	random := make([]byte, nonceBytes)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	nonce := hex.EncodeToString(random)
	timestamp := now.Unix()
	request.Header.Set(HeaderTimestamp, strconv.FormatInt(timestamp, 10))
	request.Header.Set(HeaderNonce, nonce)
	request.Header.Set(HeaderSignature, Sign(secret, request.Method, request.URL.Host, request.URL.RequestURI(), timestamp, nonce, body))
	return nil
}

// Verify validates the timestamp window, nonce shape and HMAC over body. The
// caller must check replay protection through its nonce store after this
// function succeeds.
func Verify(request *http.Request, body, secret []byte, now time.Time, skew time.Duration) (string, error) {
	timestampHeader := strings.TrimSpace(request.Header.Get(HeaderTimestamp))
	nonce := strings.TrimSpace(request.Header.Get(HeaderNonce))
	signature := strings.TrimSpace(request.Header.Get(HeaderSignature))
	if timestampHeader == "" || nonce == "" || signature == "" {
		return "", ErrMissingHeaders
	}
	timestamp, err := strconv.ParseInt(timestampHeader, 10, 64)
	if err != nil {
		return "", ErrMalformed
	}
	if !validNonce(nonce) || !strings.HasPrefix(signature, signaturePrefix) {
		return "", ErrMalformed
	}
	watermark := now.Unix()
	if timestamp < watermark-int64(skew/time.Second) || timestamp > watermark+int64(skew/time.Second) {
		return "", ErrTimestamp
	}
	expected := Sign(secret, request.Method, request.Host, request.URL.RequestURI(), timestamp, nonce, body)
	if !hmac.Equal([]byte(strings.ToLower(expected)), []byte(strings.ToLower(signature))) {
		return "", ErrSignature
	}
	return nonce, nil
}

func validNonce(nonce string) bool {
	if len(nonce) < 16 || len(nonce) > 128 {
		return false
	}
	for _, value := range nonce {
		if (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z') ||
			(value >= '0' && value <= '9') || value == '.' || value == '_' || value == '-' {
			continue
		}
		return false
	}
	return true
}
