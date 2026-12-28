package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
)

type workload struct {
	Kind  string     `json:"kind"`
	Cases []loadCase `json:"cases"`
}

type loadCase struct {
	Body   json.RawMessage `json:"body"`
	Expect string          `json:"expect"`
	Group  string          `json:"group"`
}

func readWorkload(path string, target int) (workload, error) {
	var plan workload
	data, err := os.ReadFile(path)
	if err != nil {
		return plan, err
	}
	if err := json.Unmarshal(data, &plan); err != nil {
		return plan, err
	}
	switch plan.Kind {
	case "sdk", "bid", "resolve", "impression", "settlement":
	default:
		return plan, errors.New("unknown workload kind")
	}
	if len(plan.Cases) != target {
		return plan, fmt.Errorf("workload requires exactly %d request cases", target)
	}
	for _, item := range plan.Cases {
		if len(item.Body) == 0 || item.Body[0] != '{' || item.Expect == "" || item.Group == "" {
			return plan, errors.New("every case requires an object body, expected outcome and group")
		}
		if plan.Kind == "settlement" {
			if _, err := caseURL(plan.Kind, item.Body); err != nil {
				return plan, err
			}
		}
	}
	return plan, nil
}

// caseURL restricts load generation to the local sandbox API surface.
func caseURL(kind string, body json.RawMessage) (string, error) {
	switch kind {
	case "sdk":
		return loadBaseURL("8080") + "/sdk/v1/ad-requests", nil
	case "bid":
		return loadBaseURL("8081") + "/openrtb2/bid", nil
	case "resolve":
		return loadBaseURL("8082") + "/internal/v1/audiences:resolve", nil
	case "viewability":
		return loadBaseURL("8080") + "/sdk/v1/viewability", nil
	case "impression":
		return loadBaseURL("8080") + "/sdk/v1/impressions", nil
	case "settlement":
		var notice struct {
			BidID string `json:"bid_id"`
		}
		if err := json.Unmarshal(body, &notice); err != nil || notice.BidID == "" ||
			strings.ContainsFunc(notice.BidID, func(r rune) bool {
				return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-'
			}) {
			return "", errors.New("invalid settlement bid ID")
		}
		return loadBaseURL("8081") + "/rtb/v1/billable/" + notice.BidID, nil
	default:
		return "", errors.New("unknown workload kind")
	}
}

func classifyResponse(kind string, status int, data []byte) string {
	if kind == "settlement" && status == http.StatusNoContent && len(data) == 0 {
		return "settled"
	}
	accepted := (kind == "impression" || kind == "viewability") && status == http.StatusAccepted
	if status != http.StatusOK && !accepted {
		return "unexpected_response"
	}
	var payload caseResponse
	if json.Unmarshal(data, &payload) != nil {
		return "unexpected_response"
	}
	return payload.outcome(kind, status)
}

func (payload caseResponse) outcome(kind string, status int) string {
	switch kind {
	case "sdk":
		if payload.Status == "filled" || payload.Status == "no_fill" {
			return payload.Status
		}
	case "impression", "viewability":
		if status == http.StatusAccepted && payload.Status == "accepted" {
			return payload.Status
		}
		if status == http.StatusOK && ((kind == "impression" && payload.Status == "duplicate") || (kind == "viewability" && payload.Status == "unmatched")) {
			return payload.Status
		}
	case "bid":
		return payload.bidOutcome()
	case "resolve":
		return payload.resolveOutcome()
	}
	return "unexpected_response"
}

// loadBaseURL keeps load targets on loopback; workload TLS files select HTTPS.
func loadBaseURL(port string) string {
	scheme := "http"
	if os.Getenv("OPENADS_TLS_CA_FILE") != "" {
		scheme = "https"
		if port == "8080" && os.Getenv("OPENADS_SDK_LOAD_ALT_PORTS") == "1" {
			port = "28080"
		}
	}
	return scheme + "://127.0.0.1:" + port
}

type caseResponse struct {
	Status   string            `json:"status"`
	SeatBid  []json.RawMessage `json:"seatbid"`
	NoBid    *int              `json:"nbr"`
	Segments *[]struct {
		ID string `json:"id"`
	} `json:"segments"`
}

func (payload caseResponse) bidOutcome() string {
	for _, seat := range payload.SeatBid {
		var bids struct {
			Bid []struct {
				ID string `json:"id"`
			} `json:"bid"`
		}
		if json.Unmarshal(seat, &bids) == nil && len(bids.Bid) > 0 && bids.Bid[0].ID != "" {
			return "bid"
		}
	}
	if payload.NoBid != nil {
		return "no_bid"
	}
	return "unexpected_response"
}

func (payload caseResponse) resolveOutcome() string {
	if payload.Segments != nil {
		if len(*payload.Segments) == 0 {
			return "empty"
		}
		if len(*payload.Segments) == 1 && (*payload.Segments)[0].ID == "seg-tech-enthusiasts" {
			return "segments"
		}
	}
	return "unexpected_response"
}
