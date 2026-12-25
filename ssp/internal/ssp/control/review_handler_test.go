package control

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

type reviewFakeStore struct {
	*fakeStore
	reviewResult     CreativeReviewResult
	reviews          CreativeReviewHistoryResponse
	reviewEndpoint   string
	reviewCreative   string
	reviewInput      CreativeReviewDecision
	reviewListFilter string
}

func (f *reviewFakeStore) ReviewCreative(_ context.Context, endpointID, creativeID string, input CreativeReviewDecision) (CreativeReviewResult, error) {
	f.reviewEndpoint, f.reviewCreative, f.reviewInput = endpointID, creativeID, input
	return f.reviewResult, nil
}

func (f *reviewFakeStore) ListCreativeReviews(_ context.Context, endpointID, creativeID string) (CreativeReviewHistoryResponse, error) {
	f.reviewEndpoint, f.reviewListFilter = endpointID, creativeID
	return f.reviews, nil
}

func TestAdminReviewCreativeRoute(t *testing.T) {
	store := &reviewFakeStore{fakeStore: &fakeStore{}, reviewResult: CreativeReviewResult{DSPEndpointID: strings.Repeat("a", 32), CreativeID: strings.Repeat("b", 32), ReviewState: "approved", Version: 8}}
	handler := NewAdminHandler(store, testToken, fakeRuntime{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	target := "/admin/v1/dsp-endpoints/" + strings.Repeat("a", 32) + "/creative-reviews/" + strings.Repeat("b", 32)
	response := adminRequest(t, handler, http.MethodPost, target, `{"decision":"approve","reviewer":"ops@example.test","note":"clean creative"}`, testToken)
	if response.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", response.Code, response.Body.String())
	}
	if store.reviewInput.Decision != "approved" || store.reviewInput.Reviewer != "ops@example.test" {
		t.Fatalf("unexpected review input: %+v", store.reviewInput)
	}
	var result CreativeReviewResult
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil || result.ReviewState != "approved" || result.Version != 8 {
		t.Fatalf("unexpected review result: %+v %v", result, err)
	}

	list := adminRequest(t, handler, http.MethodGet, "/admin/v1/dsp-endpoints/"+strings.Repeat("a", 32)+"/creative-reviews?creative_id="+strings.Repeat("b", 32), "", testToken)
	if list.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", list.Code, list.Body.String())
	}
	if store.reviewListFilter != strings.Repeat("b", 32) {
		t.Fatalf("creative id filter not forwarded: %q", store.reviewListFilter)
	}
}

func TestAdminReviewCreativeRequiresCreativeInPath(t *testing.T) {
	store := &reviewFakeStore{fakeStore: &fakeStore{}}
	handler := NewAdminHandler(store, testToken, fakeRuntime{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	response := adminRequest(t, handler, http.MethodPost, "/admin/v1/dsp-endpoints/"+strings.Repeat("a", 32)+"/creative-reviews", `{"decision":"approve","reviewer":"ops"}`, testToken)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", response.Code, response.Body.String())
	}
}

func TestValidateCreativeReviewDecision(t *testing.T) {
	decision := CreativeReviewDecision{Decision: "approve", Reviewer: "ops"}
	if err := ValidateCreativeReviewDecision(&decision); err != nil || decision.Decision != "approved" {
		t.Fatalf("expected approved decision, got %q err=%v", decision.Decision, err)
	}
	decision = CreativeReviewDecision{Decision: "reject", Reviewer: "ops", Note: "adult content"}
	if err := ValidateCreativeReviewDecision(&decision); err != nil || decision.Decision != "rejected" {
		t.Fatalf("expected rejected decision, got %q err=%v", decision.Decision, err)
	}
	decision = CreativeReviewDecision{Decision: "assigned", Reviewer: "ops"}
	if err := ValidateCreativeReviewDecision(&decision); err == nil {
		t.Fatal("expected invalid decision error")
	}
	decision = CreativeReviewDecision{Decision: "reject", Reviewer: " "}
	if err := ValidateCreativeReviewDecision(&decision); err == nil {
		t.Fatal("expected empty reviewer to be rejected")
	}
}
