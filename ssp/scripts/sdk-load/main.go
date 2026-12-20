// sdk-load measures the SDK ad request path in a local development sandbox.
package main

import (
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
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(item.Body)))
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
	defer response.Body.Close()
	data, err = io.ReadAll(response.Body)
	if err != nil {
		return sample{status: response.StatusCode, outcome: "transport_error", transport: transportReason(err)}, nil
	}
	return sample{status: response.StatusCode, outcome: classifyResponse(kind, response.StatusCode, data)}, data
}

const batchInterval = 10 * time.Millisecond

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
	if *views && !*billable {
		log.Fatal("viewability requires billable mode")
	}
	if (*scenario == "" && (*placement == "" || *origin == "")) || *rate <= 0 || *rate%100 != 0 || *duration < time.Second || *duration%time.Second != 0 || *concurrency <= 0 {
		log.Fatal("provide a scenario or placement and origin, positive qps (multiple of 100), whole-second duration and positive concurrency")
	}
	if *billable && *scenario != "" {
		log.Fatal("billable mode requires placement and origin without a scenario corpus")
	}

	body := fmt.Sprintf(`{"placement_id":%q,"slot":{"id":"leaderboard","width":728,"height":90},"page":{"origin":%q,"path":"/demo"}}`, *placement, *origin)
	workloadTLS, err := securehttp.Load(false)
	if err != nil {
		log.Fatal(err)
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig:     workloadTLS.Client(),
			ForceAttemptHTTP2:   workloadTLS != nil,
			MaxConnsPerHost:     *concurrency,
			MaxIdleConnsPerHost: *concurrency,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()

	target := *rate * int(*duration/time.Second)
	var plan workload
	if *scenario != "" {
		var err error
		plan, err = readWorkload(*scenario, target)
		if err != nil {
			log.Fatal(err)
		}
	}
	results := make([]sample, target)
	jobs := make(chan loadJob, *concurrency)
	// Count queued and running work against the same concurrency limit.
	inflight := make(chan struct{}, *concurrency)
	var ready, workers sync.WaitGroup
	ready.Add(*concurrency)
	var windowEnd time.Time
	for range *concurrency {
		workers.Go(func() {
			ready.Done()
			for job := range jobs {
				if *billable {
					results[job.index] = schedule(job.scheduled, windowEnd, func() sample {
						return probeWithView(client, body, *origin, *views, job.index%2 == 0)
					})
				} else if *scenario == "" {
					results[job.index] = probeScheduled(client, body, *origin, job.scheduled, windowEnd)
				} else {
					results[job.index] = schedule(job.scheduled, windowEnd, func() sample {
						return probeCase(client, plan.Kind, plan.Cases[job.index], *origin)
					})
				}
				<-inflight
			}
		})
	}
	ready.Wait()
	start := time.Now()
	windowEnd = start.Add(*duration)
	batchCount := int(*duration / batchInterval)
	batchSize := *rate / 100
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

	statuses := map[int]int{}
	outcomes := map[string]int{}
	groupLatencies := map[string][]time.Duration{}
	mismatches := map[string]int{}
	transport := map[string]int{}
	dispatchDelays := make([]time.Duration, 0, launched)
	latencies := make([]time.Duration, 0, launched)
	sentPer100ms := make([]int, int(*duration/(100*time.Millisecond)))
	lateDispatches := 0
	writtenInWindow, writtenAfterWindow, notWritten := 0, 0, 0
	writeDispatchDelays := make([]time.Duration, 0, launched)
	for _, result := range results {
		if result.outcome == "" {
			continue
		}
		statuses[result.status]++
		outcomes[result.outcome]++
		if result.group != "" {
			groupLatencies[result.group] = append(groupLatencies[result.group], result.elapsed)
			if result.expect != result.outcome {
				mismatches[result.group]++
			}
		}
		if result.transport != "" {
			transport[result.transport]++
		}
		dispatchDelays = append(dispatchDelays, result.dispatchDelay)
		if result.dispatchDelay >= batchInterval {
			lateDispatches++
		}
		switch {
		case result.writtenAt.IsZero():
			notWritten++
		case !result.writtenAt.Before(windowEnd):
			writtenAfterWindow++
		default:
			writtenInWindow++
			sentPer100ms[int(result.writtenAt.Sub(start)/(100*time.Millisecond))]++
		}
		if !result.writtenAt.IsZero() {
			writeDispatchDelays = append(writeDispatchDelays, result.writtenAt.Sub(result.dispatchAt)+result.dispatchDelay)
		}
		latencies = append(latencies, result.elapsed)
	}
	sent := len(latencies)
	slices.Sort(latencies)
	slices.Sort(dispatchDelays)
	slices.Sort(writeDispatchDelays)
	percentile := func(values []time.Duration, p int) float64 {
		if len(values) == 0 {
			return 0
		}
		return float64(values[(p*len(values)+99)/100-1]) / float64(time.Millisecond)
	}
	groups := map[string]map[string]any{}
	for group, values := range groupLatencies {
		slices.Sort(values)
		groups[group] = map[string]any{
			"sent": len(values), "mismatched": mismatches[group],
			"p95_ms": percentile(values, 95), "p99_ms": percentile(values, 99),
		}
	}
	report := map[string]any{
		"window_seconds": duration.Seconds(), "target_qps": *rate, "target": target,
		"window_started_at": start.UTC().Format(time.RFC3339Nano),
		"window_ended_at":   windowEnd.UTC().Format(time.RFC3339Nano),
		"sent":              sent, "not_sent": target - sent, "http_status": statuses, "outcomes": outcomes,
		"missed_schedule": batchMissed + launched - sent, "concurrency_limited": concurrencyLimited,
		"missed_batch_schedule": batchMissed, "missed_worker_schedule": launched - sent,
		"p50_ms": percentile(latencies, 50), "p95_ms": percentile(latencies, 95), "p99_ms": percentile(latencies, 99),
		"dispatch_p99_ms": percentile(dispatchDelays, 99), "transport_errors": transport, "groups": groups,
		"dispatch_max_ms": percentile(dispatchDelays, 100), "late_dispatches": lateDispatches,
		"sent_per_100ms": sentPer100ms,
		"attempted":      sent, "written_in_window": writtenInWindow,
		"written_after_window": writtenAfterWindow, "not_written": notWritten,
		"write_dispatch_p99_ms": percentile(writeDispatchDelays, 99),
		"write_dispatch_max_ms": percentile(writeDispatchDelays, 100),
	}
	if *billable {
		report["billable"] = summarizeBillable(results, start, *duration)
		if *views {
			report["viewability"] = summarizeViews(results)
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		log.Fatal(err)
	}
}
