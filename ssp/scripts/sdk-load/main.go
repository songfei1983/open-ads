// sdk-load measures the SDK ad request path in a local development sandbox.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/songfei1983/open-ads/identity/securehttp"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type sample struct {
	view                *viewSample
	elapsed             time.Duration
	dispatchDelay       time.Duration
	dispatchAt          time.Time
	writtenAt           time.Time
	status              int
	outcome             string
	transport           string
	group               string
	expect              string
	sdkElapsed          time.Duration
	impressionElapsed   time.Duration
	impressionWrittenAt time.Time
	impressionStatus    int
	stage               string
}

type loadJob struct {
	index     int
	scheduled time.Time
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
	return schedule(scheduled, windowEnd, func() sample { return probe(client, body, origin) })
}

func schedule(scheduled, windowEnd time.Time, run func() sample) sample {
	start := time.Now()
	if !start.Before(windowEnd) {
		return sample{}
	}
	result := run()
	result.elapsed = time.Since(start)
	result.dispatchDelay = start.Sub(scheduled)
	result.dispatchAt = start
	return result
}

func probe(client *http.Client, body, origin string) sample {
	return probeCase(client, "sdk", loadCase{Body: json.RawMessage(body)}, origin)
}

func probeCase(client *http.Client, kind string, item loadCase, origin string) (result sample) {
	result, _ = probeHTTP(client, kind, item, origin)
	return result
}

func probeHTTP(client *http.Client, kind string, item loadCase, origin string) (result sample, data []byte) {
	var writtenAt atomic.Pointer[time.Time]
	defer func() {
		result.group = item.Group
		result.expect = item.Expect
		if written := writtenAt.Load(); written != nil {
			result.writtenAt = *written
		}
	}()
	url, err := caseURL(kind, item.Body)
	if err != nil {
		return sample{outcome: "request_error"}, nil
	}
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader(string(item.Body)))
	if err != nil {
		return sample{outcome: "request_error"}, nil
	}
	request.Header.Set("Content-Type", "application/json")
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				now := time.Now()
				writtenAt.CompareAndSwap(nil, &now)
			}
		},
	}))
	response, err := client.Do(request)
	if err != nil {
		return sample{outcome: "transport_error", transport: transportReason(err)}, nil
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Print("close load response failed")
		}
	}()
	data, err = io.ReadAll(response.Body)
	if err != nil {
		return sample{status: response.StatusCode, outcome: "transport_error", transport: transportReason(err)}, nil
	}
	return sample{status: response.StatusCode, outcome: classifyResponse(kind, response.StatusCode, data)}, data
}

const batchInterval = 10 * time.Millisecond

type loadOptions struct {
	placement, origin, scenario string
	rate, concurrency           int
	duration                    time.Duration
	billable, views             bool
}

func main() {
	placement := flag.String("placement", "", "sandbox placement ID")
	origin := flag.String("origin", "", "sandbox placement origin")
	rate := flag.Int("qps", 300, "scheduled requests per second, in multiples of 100")
	duration := flag.Duration("duration", 20*time.Second, "measurement window, in multiples of one second")
	concurrency := flag.Int("concurrency", 512, "maximum simultaneous requests")
	scenario := flag.String("scenario", "", "local workload JSON prepared by release-load")
	billable := flag.Bool("billable", false, "report one fresh impression after each filled SDK response")
	views := flag.Bool("viewability", false, "send synthetic viewability plus an opposite replay on each accepted impression")
	flag.Parse()

	options := loadOptions{*placement, *origin, *scenario, *rate, *concurrency, *duration, *billable, *views}
	if err := options.run(); err != nil {
		log.Fatal(err)
	}
}

func (o loadOptions) validate() error {
	if o.views && !o.billable {
		return errors.New("viewability requires billable mode")
	}
	if (o.scenario == "" && (o.placement == "" || o.origin == "")) || o.rate <= 0 || o.rate%100 != 0 || o.duration < time.Second || o.duration%time.Second != 0 || o.concurrency <= 0 {
		return errors.New("provide a scenario or placement and origin, positive qps (multiple of 100), whole-second duration and positive concurrency")
	}
	if o.billable && o.scenario != "" {
		return errors.New("billable mode requires placement and origin without a scenario corpus")
	}

	return nil
}

func (o loadOptions) run() error {
	if err := o.validate(); err != nil {
		return err
	}
	body := fmt.Sprintf(`{"placement_id":%q,"slot":{"id":"leaderboard","width":728,"height":90},"page":{"origin":%q,"path":"/demo"}}`, o.placement, o.origin)
	workloadTLS, err := securehttp.Load(false)
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig:     workloadTLS.Client(),
			ForceAttemptHTTP2:   workloadTLS != nil,
			MaxConnsPerHost:     o.concurrency,
			MaxIdleConnsPerHost: o.concurrency,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()

	target := o.rate * int(o.duration/time.Second)
	var plan workload
	if o.scenario != "" {
		var err error
		plan, err = readWorkload(o.scenario, target)
		if err != nil {
			return err
		}
	}

	results, window := o.execute(client, body, plan, target)
	report := o.report(results, window)
	return json.NewEncoder(os.Stdout).Encode(report)
}

type loadWindow struct {
	start, end                time.Time
	launched, missed, limited int
}

func (o loadOptions) execute(client *http.Client, body string, plan workload, target int) ([]sample, loadWindow) {
	results := make([]sample, target)
	jobs := make(chan loadJob, o.concurrency)
	// Count queued and running work against the same concurrency limit.
	inflight := make(chan struct{}, o.concurrency)
	var ready, workers sync.WaitGroup
	ready.Add(o.concurrency)
	var windowEnd time.Time
	for range o.concurrency {
		workers.Go(func() {
			ready.Done()
			for job := range jobs {
				switch {
				case o.billable:
					results[job.index] = schedule(job.scheduled, windowEnd, func() sample {
						return probeWithView(client, body, o.origin, o.views, job.index%2 == 0)
					})
				case o.scenario == "":
					results[job.index] = probeScheduled(client, body, o.origin, job.scheduled, windowEnd)
				default:
					results[job.index] = schedule(job.scheduled, windowEnd, func() sample {
						return probeCase(client, plan.Kind, plan.Cases[job.index], o.origin)
					})
				}
				<-inflight
			}
		})
	}
	ready.Wait()
	start := time.Now()
	windowEnd = start.Add(o.duration)
	batchCount := int(o.duration / batchInterval)
	batchSize := o.rate / 100
	batchMissed, launched, concurrencyLimited := 0, 0, 0
	for batch := range batchCount {
		scheduled := start.Add(time.Duration(batch) * batchInterval)
		time.Sleep(time.Until(scheduled))
		now := time.Now()
		if !now.Before(windowEnd) {
			batchMissed += (batchCount - batch) * batchSize
			break
		}
		for offset := range batchSize {
			select {
			case inflight <- struct{}{}:
				launched++
				jobs <- loadJob{index: batch*batchSize + offset, scheduled: scheduled}
			default:
				concurrencyLimited++
			}
		}
	}
	close(jobs)
	time.Sleep(time.Until(windowEnd))
	workers.Wait()

	return results, loadWindow{start, windowEnd, launched, batchMissed, concurrencyLimited}
}

type loadStats struct {
	statuses                                                        map[int]int
	outcomes, mismatches, transport                                 map[string]int
	groupLatencies                                                  map[string][]time.Duration
	dispatchDelays, latencies, writeDispatchDelays                  []time.Duration
	sentPer100ms                                                    []int
	lateDispatches, writtenInWindow, writtenAfterWindow, notWritten int
}

func (o loadOptions) collect(results []sample, window loadWindow) loadStats {
	var stats loadStats
	launched, start, windowEnd := window.launched, window.start, window.end
	stats.statuses = map[int]int{}
	stats.outcomes = map[string]int{}
	stats.groupLatencies = map[string][]time.Duration{}
	stats.mismatches = map[string]int{}
	stats.transport = map[string]int{}
	stats.dispatchDelays = make([]time.Duration, 0, launched)
	stats.latencies = make([]time.Duration, 0, launched)
	stats.sentPer100ms = make([]int, int(o.duration/(100*time.Millisecond)))

	stats.writeDispatchDelays = make([]time.Duration, 0, launched)
	for _, result := range results {
		if result.outcome == "" {
			continue
		}
		stats.statuses[result.status]++
		stats.outcomes[result.outcome]++
		if result.group != "" {
			stats.groupLatencies[result.group] = append(stats.groupLatencies[result.group], result.elapsed)
			if result.expect != result.outcome {
				stats.mismatches[result.group]++
			}
		}
		if result.transport != "" {
			stats.transport[result.transport]++
		}
		stats.dispatchDelays = append(stats.dispatchDelays, result.dispatchDelay)
		if result.dispatchDelay >= batchInterval {
			stats.lateDispatches++
		}
		switch {
		case result.writtenAt.IsZero():
			stats.notWritten++
		case !result.writtenAt.Before(windowEnd):
			stats.writtenAfterWindow++
		default:
			stats.writtenInWindow++
			stats.sentPer100ms[int(result.writtenAt.Sub(start)/(100*time.Millisecond))]++
		}
		if !result.writtenAt.IsZero() {
			stats.writeDispatchDelays = append(stats.writeDispatchDelays, result.writtenAt.Sub(result.dispatchAt)+result.dispatchDelay)
		}
		stats.latencies = append(stats.latencies, result.elapsed)
	}

	return stats
}

func (o loadOptions) report(results []sample, window loadWindow) map[string]any {
	stats := o.collect(results, window)
	start, windowEnd := window.start, window.end
	batchMissed, launched, concurrencyLimited := window.missed, window.launched, window.limited
	target := len(results)
	sent := len(stats.latencies)
	slices.Sort(stats.latencies)
	slices.Sort(stats.dispatchDelays)
	slices.Sort(stats.writeDispatchDelays)
	percentile := func(values []time.Duration, p int) float64 {
		if len(values) == 0 {
			return 0
		}
		return float64(values[(p*len(values)+99)/100-1]) / float64(time.Millisecond)
	}
	groups := map[string]map[string]any{}
	for group, values := range stats.groupLatencies {
		slices.Sort(values)
		groups[group] = map[string]any{
			"sent": len(values), "mismatched": stats.mismatches[group],
			"p95_ms": percentile(values, 95), "p99_ms": percentile(values, 99),
		}
	}
	report := map[string]any{
		"window_seconds": o.duration.Seconds(), "target_qps": o.rate, "target": target,
		"window_started_at": start.UTC().Format(time.RFC3339Nano),
		"window_ended_at":   windowEnd.UTC().Format(time.RFC3339Nano),
		"sent":              sent, "not_sent": target - sent, "http_status": stats.statuses, "outcomes": stats.outcomes,
		"missed_schedule": batchMissed + launched - sent, "concurrency_limited": concurrencyLimited,
		"missed_batch_schedule": batchMissed, "missed_worker_schedule": launched - sent,
		"p50_ms": percentile(stats.latencies, 50), "p95_ms": percentile(stats.latencies, 95), "p99_ms": percentile(stats.latencies, 99),
		"dispatch_p99_ms": percentile(stats.dispatchDelays, 99), "transport_errors": stats.transport, "groups": groups,
		"dispatch_max_ms": percentile(stats.dispatchDelays, 100), "late_dispatches": stats.lateDispatches,
		"sent_per_100ms": stats.sentPer100ms,
		"attempted":      sent, "written_in_window": stats.writtenInWindow,
		"written_after_window": stats.writtenAfterWindow, "not_written": stats.notWritten,
		"write_dispatch_p99_ms": percentile(stats.writeDispatchDelays, 99),
		"write_dispatch_max_ms": percentile(stats.writeDispatchDelays, 100),
	}
	if o.billable {
		report["billable"] = summarizeBillable(results, start, o.duration)
		if o.views {
			report["viewability"] = summarizeViews(results)
		}
	}
	return report
}
