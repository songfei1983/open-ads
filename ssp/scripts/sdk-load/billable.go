package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"
)

// probeBillable obtains a fresh token, so a long run never reuses an old reservation.
func probeBillable(client *http.Client, body, origin string) sample {
	started := time.Now()
	result, data := probeHTTP(client, "sdk", loadCase{Body: json.RawMessage(body)}, origin)
	result.sdkElapsed = time.Since(started)
	result.stage = "sdk"
	if result.outcome == "no_fill" {
		var response struct {
			Diagnostics struct {
				Outcome string `json:"outcome"`
			} `json:"diagnostics"`
		}
		if json.Unmarshal(data, &response) != nil || response.Diagnostics.Outcome != "no_fill" {
			result.outcome = "unclassified_no_fill"
		}
	}
	if result.outcome != "filled" {
		return result
	}
	var ad struct {
		Ad struct {
			EventToken string `json:"event_token"`
		} `json:"ad"`
	}
	if json.Unmarshal(data, &ad) != nil || ad.Ad.EventToken == "" {
		result.outcome = "unexpected_response"
		return result
	}
	payload, err := json.Marshal(struct {
		EventToken string `json:"event_token"`
	}{ad.Ad.EventToken})
	if err != nil {
		result.outcome = "request_error"
		return result
	}
	started = time.Now()
	result.stage = "impression"
	impression := probeCase(client, "impression", loadCase{Body: payload}, "")
	result.impressionElapsed = time.Since(started)
	result.impressionWrittenAt = impression.writtenAt
	result.impressionStatus = impression.status
	result.outcome = impression.outcome
	result.transport = impression.transport
	return result
}

func latencySummary(values []time.Duration) map[string]any {
	slices.Sort(values)
	percentile := func(p int) float64 {
		if len(values) == 0 {
			return 0
		}
		return float64(values[(p*len(values)+99)/100-1]) / float64(time.Millisecond)
	}
	return map[string]any{"count": len(values), "p50_ms": percentile(50), "p95_ms": percentile(95), "p99_ms": percentile(99)}
}

func summarizeBillable(results []sample, start time.Time, duration time.Duration) map[string]any {
	minutes := make([][]sample, int((duration+time.Minute-1)/time.Minute))
	var sdk, impression []time.Duration
	statuses := map[int]int{}
	written, afterWindow := 0, 0
	stages, transports := stageCounts(results)
	for _, result := range results {
		if result.outcome == "" {
			continue
		}
		sdk = append(sdk, result.sdkElapsed)
		if result.impressionElapsed > 0 {
			impression = append(impression, result.impressionElapsed)
			statuses[result.impressionStatus]++
		}
		if !result.impressionWrittenAt.IsZero() {
			written++
			if !result.impressionWrittenAt.Before(start.Add(duration)) {
				afterWindow++
			}
		}
		index := int(result.dispatchAt.Sub(start) / time.Minute)
		if index >= 0 && index < len(minutes) {
			minutes[index] = append(minutes[index], result)
		}
	}
	windows := make([]map[string]any, len(minutes))
	for index, samples := range minutes {
		var sdkTimes, impressionTimes, operationTimes []time.Duration
		outcomes := map[string]int{}
		for _, result := range samples {
			sdkTimes = append(sdkTimes, result.sdkElapsed)
			operationTimes = append(operationTimes, result.elapsed)
			if result.impressionElapsed > 0 {
				impressionTimes = append(impressionTimes, result.impressionElapsed)
			}
			outcomes[result.outcome]++
		}
		windows[index] = map[string]any{"minute": index, "sdk": latencySummary(sdkTimes),
			"impression": latencySummary(impressionTimes), "operation": latencySummary(operationTimes), "outcomes": outcomes}
		stageOutcomes, stageTransports := stageCounts(samples)
		windows[index]["stage_outcomes"], windows[index]["stage_transport_errors"] = stageOutcomes, stageTransports
	}
	return map[string]any{"sdk": latencySummary(sdk), "impression": latencySummary(impression),
		"impression_written": written, "impression_written_after_window": afterWindow,
		"impression_http_status": statuses, "minutes": windows, "stage_outcomes": stages, "stage_transport_errors": transports}
}

func stageCounts(results []sample) (map[string]map[string]int, map[string]map[string]int) {
	outcomes, transports := map[string]map[string]int{}, map[string]map[string]int{}
	for _, result := range results {
		if result.outcome == "" {
			continue
		}
		if outcomes[result.stage] == nil {
			outcomes[result.stage] = map[string]int{}
		}
		outcomes[result.stage][result.outcome]++
		if result.transport != "" {
			if transports[result.stage] == nil {
				transports[result.stage] = map[string]int{}
			}
			transports[result.stage][result.transport]++
		}
	}
	return outcomes, transports
}
