//go:build measurementlive

package http

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// SyntheticMedia adds a one-frame lookup contract to a fresh contextual
// server. Only canonical fixture bytes may opt in. All other signed media
// continues anonymously under the independently configured context contract.
func (s *Server) SyntheticMedia(supply, endpoint, bidURL, digest string, port int, server *x509.Certificate, cert tls.Certificate) http.Handler {
	h := s.SyntheticContext(supply, endpoint, bidURL, "")
	project := s.project
	roots := x509.NewCertPool()
	roots.AddCert(server)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{cert}}}, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s.project = func(body []byte, id string, r *supplyRequest) int {
		if status := project(body, id, r); status != 0 {
			return status
		}
		sum := sha256.Sum256(append([]byte("synthetic-media/v1\x00"+id+"\x00"), body...))
		if hex.EncodeToString(sum[:]) == digest {
			r.lookup = func(ctx context.Context) {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://127.0.0.1:"+strconv.Itoa(port)+"/internal/v1/media-lookup", strings.NewReader(digest))
				if err != nil {
					return
				}
				resp, err := client.Do(req)
				if err != nil {
					return
				}
				if resp.Body.Close() != nil || resp.StatusCode != http.StatusNoContent {
					return
				}
			}
		}
		return 0
	}
	return h
}
