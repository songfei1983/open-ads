// sdk-load measures the SDK ad request path in a local development sandbox.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

type sample struct {
	elapsed       time.Duration
	dispatchDelay time.Duration
	status        int
	outcome       string
	transport     string
}

func transportReason(err error) string {
	var networkErr net.Error
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "truncated_response"
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return "address_unavailable"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection_reset"
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		return "file_descriptor_limit"
	case errors.As(err, &networkErr) && networkErr.Timeout():
		return "timeout"
	default:
		return "other"
	}
}

func probeScheduled(client *http.Client, body, origin string, scheduled, windowEnd time.Time) sample {
	start := time.Now()
	if !start.Before(windowEnd) || !start.Before(scheduled.Add(batchInterval)) {
		return sample{}
	}
	result := probe(client, body, origin)
	result.elapsed = time.Since(start)
	result.dispatchDelay = start.Sub(scheduled)
	return result
}

func probe(client *http.Client, body, origin string) sample {
	request, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:8080/sdk/v1/ad-requests", strings.NewReader(body))
	if err != nil {
		return sample{outcome: "request_error"}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", origin)
	response, err := client.Do(request)
	if err != nil {
		return sample{outcome: "transport_error", transport: transportReason(err)}
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return sample{status: response.StatusCode, outcome: "transport_error", transport: transportReason(err)}
	}
	var payload struct {
		Status string `json:"status"`
	}
	outcome := "unexpected_response"
	if err := json.Unmarshal(data, &payload); err == nil && response.StatusCode == http.StatusOK {
		switch payload.Status {
		case "filled", "no_fill":
			outcome = payload.Status
		}
	}
	return sample{status: response.StatusCode, outcome: outcome}
}

const batchInterval = 10 * time.Millisecond

func main() {
	placement := flag.String("placement", "", "sandbox placement ID")
	origin := flag.String("origin", "", "sandbox placement origin")
	rate := flag.Int("qps", 300, "scheduled requests per second, in multiples of 100")
	duration := flag.Duration("duration", 20*time.Second, "measurement window, in multiples of one second")
	concurrency := flag.Int("concurrency", 512, "maximum simultaneous requests")
	flag.Parse()
	if *placement == "" || *origin == "" || *rate <= 0 || *rate%100 != 0 || *duration < time.Second || *duration%time.Second != 0 || *concurrency <= 0 {
		log.Fatal("provide placement, origin, positive qps (multiple of 100), whole-second duration and positive concurrency")
	}

	body := fmt.Sprintf(`{"placement_id":%q,"slot":{"id":"leaderboard","width":728,"height":90},"page":{"origin":%q,"path":"/demo"}}`, *placement, *origin)
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			MaxConnsPerHost:     *concurrency,
			MaxIdleConnsPerHost: *concurrency,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()

	target := *rate * int(*duration/time.Second)
	results := make([]sample, target)
	inflight := make(chan struct{}, *concurrency)
	var group sync.WaitGroup
	start := time.Now()
	windowEnd := start.Add(*duration)
	launched, concurrencyLimited := 0, 0
	for batch := range int(*duration / batchInterval) {
		scheduled := start.Add(time.Duration(batch) * batchInterval)
		time.Sleep(time.Until(scheduled))
		now := time.Now()
		if !now.Before(windowEnd) {
			break
		}
		if !now.Before(scheduled.Add(batchInterval)) {
			continue
		}
		for range *rate / 100 {
			select {
			case inflight <- struct{}{}:
				index := launched
				launched++
				group.Go(func() {
					defer func() { <-inflight }()
					results[index] = probeScheduled(client, body, *origin, scheduled, windowEnd)
				})
			default:
				concurrencyLimited++
			}
		}
	}
	time.Sleep(time.Until(windowEnd))
	group.Wait()

	statuses := map[int]int{}
	outcomes := map[string]int{}
	transport := map[string]int{}
	dispatchDelays := make([]time.Duration, 0, launched)
	latencies := make([]time.Duration, 0, launched)
	for _, result := range results[:launched] {
		if result.outcome == "" {
			continue
		}
		statuses[result.status]++
		outcomes[result.outcome]++
		if result.transport != "" {
			transport[result.transport]++
		}
		dispatchDelays = append(dispatchDelays, result.dispatchDelay)
		latencies = append(latencies, result.elapsed)
	}
	sent := len(latencies)
	slices.Sort(latencies)
	slices.Sort(dispatchDelays)
	percentile := func(values []time.Duration, p int) float64 {
		if sent == 0 {
			return 0
		}
		return float64(values[(p*sent+99)/100-1]) / float64(time.Millisecond)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"window_seconds": duration.Seconds(), "target_qps": *rate, "target": target,
		"sent": sent, "not_sent": target - sent, "http_status": statuses, "outcomes": outcomes,
		"missed_schedule": target - sent - concurrencyLimited, "concurrency_limited": concurrencyLimited,
		"p50_ms": percentile(latencies, 50), "p95_ms": percentile(latencies, 95), "p99_ms": percentile(latencies, 99),
		"dispatch_p99_ms": percentile(dispatchDelays, 99), "transport_errors": transport,
	}); err != nil {
		log.Fatal(err)
	}
}
