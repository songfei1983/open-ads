package auction

import (
	"context"
	"errors"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Notify delivers win and loss notices once the auction outcome is final.
// Only explicitly replay-safe callbacks can retry. Billable outbox delivery is separate.
func (e *Engine) Notify(ctx context.Context, outcome Outcome) {
	if len(outcome.Notices) == 0 {
		return
	}
	client := e.NoticeClient
	if client == nil {
		client = &http.Client{
			Timeout:       500 * time.Millisecond,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	timeout := e.NoticeTimeout
	if timeout <= 0 {
		timeout = 300 * time.Millisecond
	}
	semaphore := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, notice := range outcome.Notices {
		notice := notice
		wg.Add(1)
		semaphore <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-semaphore }()
			e.deliverNotice(ctx, client, notice, timeout)

		}()
	}
	wg.Wait()
}

func (e *Engine) deliverNotice(ctx context.Context, client *http.Client, notice Notice, timeout time.Duration) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, expandNoticeURL(notice.URL, notice), nil)
	if err != nil {
		e.observeNotice(false, notice.NoticeID, err)
		return
	}
	request.Header.Set("X-Notice-ID", notice.NoticeID)
	request.Header.Set("Accept", "application/json")
	if err := e.signNotice(request, notice.signingSecret); err != nil {
		e.observeNotice(false, notice.NoticeID, err)
		return
	}
	ok, retry, err := sendNotice(client, request, timeout)
	if retry && notice.ReplaySafe && notice.NoticeID != "" && ctx.Err() == nil {
		e.retryNotice(ctx, client, request, notice, timeout, ok, err)
		return

	}
	e.observeNotice(ok, notice.NoticeID, err)
}

func (e *Engine) retryNotice(ctx context.Context, client *http.Client, request *http.Request, notice Notice, timeout time.Duration, ok bool, err error) {
	// Spread simultaneous timeouts using the stable notice digest.
	delay := time.Duration(25+notice.NoticeID[0]%50) * time.Millisecond
	select {
	case <-ctx.Done():
		e.observeNotice(false, notice.NoticeID, ctx.Err())
		return
	case <-time.After(delay):
	}
	if ctx.Err() == nil {
		if e.Metrics != nil {
			e.Metrics.ObserveNoticeRetry()
		}
		if err := e.signNotice(request, notice.signingSecret); err != nil {
			e.observeNotice(false, notice.NoticeID, err)
			return
		}
		ok, _, err = sendNotice(client, request, timeout)
		if ok && e.Logger != nil {
			e.Logger.Info("DSP notice retry delivered", "notice_id", notice.NoticeID)
		}
	}
	e.observeNotice(ok, notice.NoticeID, err)
}

func (e *Engine) signNotice(request *http.Request, endpointSecret string) error {
	secret := e.NoticeSigningSecret
	if endpointSecret != "" {
		secret = []byte(endpointSecret)
	}
	if len(secret) == 0 {
		return nil
	}
	return requestauth.SignRequest(request, nil, secret, e.now())
}

func sendNotice(client *http.Client, request *http.Request, timeout time.Duration) (ok, retry bool, err error) {
	ctx, cancel := context.WithTimeout(request.Context(), timeout)
	defer cancel()
	response, err := telemetry.Do(client, request.Clone(ctx), "ssp.dsp.notice")
	if err != nil {
		return false, errors.Is(err, context.DeadlineExceeded), err
	}
	defer closeBidBody(response.Body)
	code := response.StatusCode
	return code >= 200 && code < 300, code == 500 || code == 502 || code == 503 || code == 504, nil
}

func (e *Engine) observeNotice(ok bool, noticeID string, err error) {
	if e.Metrics != nil {
		e.Metrics.ObserveNotice(ok)
	}
	if !ok && e.Logger != nil {
		// http.Client errors embed the full URL, including its bearer reference.
		kind := "http_status"
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			kind = "deadline_exceeded"
		case errors.Is(err, context.Canceled):
			kind = "canceled"
		case err != nil:
			kind = "transport"
		}
		e.Logger.Warn("DSP notice delivery failed", "notice_id", noticeID, "error_class", kind)
	}
}

func expandNoticeURL(raw string, notice Notice) string {
	expanded := strings.ReplaceAll(raw, "${AUCTION_PRICE}", FormatCPMMicros(notice.PriceMicros))
	return strings.ReplaceAll(expanded, "${AUCTION_LOSS}", strconv.Itoa(notice.Reason))
}

// DeliveryURL returns the nurl/lurl with the mandatory auction macros expanded.
// The durable notice outbox uses this at send time.
func (n Notice) DeliveryURL() string { return expandNoticeURL(n.URL, n) }

// SigningSecretBytes exposes the endpoint-specific callback secret to the
// outbox without exporting the field to JSON or logs.
func (n Notice) SigningSecretBytes() []byte {
	if n.signingSecret == "" {
		return nil
	}
	return []byte(n.signingSecret)
}
