// Package internalapi serves the DMP internal API used by trusted adapters:
// snapshot import/verification (and, in later iterations, publication,
// audience resolution and revocation).
package internalapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/identity"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/authn"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/gate"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/observability"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/retention"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/revocation"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

// SnapshotService is the trusted-adapter view of the snapshot lifecycle.
type SnapshotService interface {
	CreateJob(ctx context.Context, input snapshot.CreateJobInput) (snapshot.Job, error)
	ListJobs(ctx context.Context) ([]snapshot.Job, error)
	GetJob(ctx context.Context, snapshotID string) (snapshot.Job, error)
	AppendRows(ctx context.Context, snapshotID string, rows []snapshot.MemberRow) (snapshot.AppendResult, error)
	Verify(ctx context.Context, snapshotID string) (snapshot.Job, error)
	Publish(ctx context.Context, snapshotID string) (snapshot.Job, error)
	DeleteSnapshot(ctx context.Context, snapshotID string) (uint64, error)
	ListCurrentPublications(ctx context.Context) ([]snapshot.Publication, error)
	Resolve(ctx context.Context, input snapshot.ResolveInput) (snapshot.ResolveResult, error)
}

// DenyGate is the online revocation barrier the resolver admits against.
type DenyGate interface {
	Admit(ctx context.Context, namespace, token, leaseID string) error
	Finalize(ctx context.Context, namespace, token, leaseID string) error
	Deny(ctx context.Context, namespace, token, reason string) (uint64, error)
	InFlight(ctx context.Context, namespace, token string) (uint64, error)
	Epoch(ctx context.Context) (uint64, error)
}

// Revocations persists tombstones and their processing status.
type Revocations interface {
	Record(ctx context.Context, request revocation.Request) error
	AppendStatus(ctx context.Context, status revocation.Status) (revocation.Status, error)
	LatestStatus(ctx context.Context, revocationID string) (revocation.Status, error)
	ListStatuses(ctx context.Context, limit int) ([]revocation.Status, error)
}

// RetentionService runs and reports the retention policy.
type RetentionService interface {
	RunOnce(ctx context.Context) (retention.Report, error)
	Policy() retention.Policy
}

// HandlerOptions carries the trusted-adapter dependency set.
type HandlerOptions struct {
	RequireResolvePrincipal bool
	// Authenticator identifies trusted callers. Token/AdminToken build the
	// default sandbox credential set when it is nil.
	Authenticator authn.Authenticator
	Token         string
	AdminToken    string
	// TenantID is the single tenant this data plane serves; every authenticated
	// principal must match it and resolve requests are bound to it.
	TenantID    string
	Snapshots   SnapshotService
	Gate        DenyGate
	Revocations Revocations
	Retention   RetentionService
	// Idempotency replays a stored response for a repeated Idempotency-Key;
	// when nil, requests carrying the header are refused.
	Idempotency IdempotencyStoreAPI
	// Metrics records the business signals; nil disables them.
	Metrics *observability.DMPMetrics
	Logger  *slog.Logger
}

// NewHandler returns the internal API. Every request must present the internal
// bearer token: this surface is only for trusted tokenization/import adapters,
// never for browsers or anonymous callers.
func NewHandler(opts HandlerOptions) http.Handler {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	authenticator := opts.Authenticator
	if authenticator == nil {
		authenticator = sandboxAuthenticator(opts.Token, opts.AdminToken)
	}
	h := &handler{requireResolvePrincipal: opts.RequireResolvePrincipal, idempotency: opts.Idempotency, authenticator: authenticator, tenantID: opts.TenantID, snapshots: opts.Snapshots, gate: opts.Gate,
		revocations: opts.Revocations, retention: opts.Retention, logger: logger, metrics: opts.Metrics,
		configured: opts.Authenticator != nil || opts.Token != "" || opts.AdminToken != ""}
	return h.authenticate(h)
}

// sandboxAuthenticator keeps the shared-token profile working while scopes stay
// explicit; D-01 replaces it with mTLS workload identities.
func sandboxAuthenticator(token, adminToken string) authn.Authenticator {
	all := []authn.Scope{authn.ScopeSnapshotsRead, authn.ScopeSnapshotsWrite, authn.ScopeIdentityRevoke, authn.ScopeRetentionRun}
	return authn.NewBearerAuth(
		authn.Credential{Token: token, Caller: "trusted-adapter", Scopes: all},
		authn.Credential{Token: adminToken, Caller: "operator", Scopes: all},
	)
}

// IdempotencyStoreAPI records and replays idempotent responses.
type IdempotencyStoreAPI interface {
	Lookup(ctx context.Context, key, route string) (IdempotencyRecord, bool, error)
	Save(ctx context.Context, record IdempotencyRecord) error
}

type handler struct {
	requireResolvePrincipal bool
	idempotency             IdempotencyStoreAPI
	authenticator           authn.Authenticator
	tenantID                string
	configured              bool
	snapshots               SnapshotService
	gate                    DenyGate
	revocations             Revocations
	retention               RetentionService
	metrics                 *observability.DMPMetrics
	logger                  *slog.Logger
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/internal/v1"), "/")
	parts := strings.Split(path, "/")
	switch {
	case parts[0] == "snapshots":
		h.routeSnapshot(w, r, parts)
	case path == "publications":
		if h.allow(w, r, http.MethodGet, authn.ScopeSnapshotsRead) {
			h.listPublications(w, r)
		}
	case path == "audiences:resolve":
		if h.allow(w, r, http.MethodPost, authn.ScopeAudiencesResolve) {
			h.resolveAudience(w, r)
		}
	case path == "identity:revoke":
		if h.allow(w, r, http.MethodPost, authn.ScopeIdentityRevoke) {
			h.withIdempotency("identity:revoke", h.revokeIdentity)(w, r)
		}
	case parts[0] == "identity-revocations":
		h.routeRevocations(w, r, parts)
	case path == "retention:run":
		if h.allow(w, r, http.MethodPost, authn.ScopeRetentionRun) {
			h.runRetention(w, r)
		}
	case path == "retention:policy":
		if h.allow(w, r, http.MethodGet, authn.ScopeSnapshotsRead) {
			h.retentionPolicy(w, r)
		}
	default:
		notFound(w, r)
	}
}

func (h *handler) routeRevocations(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) > 2 {
		notFound(w, r)
		return
	}
	if !h.allow(w, r, http.MethodGet, authn.ScopeSnapshotsRead) {
		return
	}
	if len(parts) == 2 {
		h.getRevocation(w, r, parts[1])
		return
	}
	h.listRevocations(w, r)
}

func (h *handler) routeSnapshot(w http.ResponseWriter, r *http.Request, parts []string) {
	switch len(parts) {
	case 1:
		h.serveSnapshots(w, r)
	case 2:
		if h.allow(w, r, http.MethodGet, authn.ScopeSnapshotsRead) {
			h.getSnapshot(w, r, parts[1])
		}
	case 3:
		h.serveSnapshotAction(w, r, parts[1], parts[2])
	default:
		notFound(w, r)
	}
}

func (h *handler) allow(w http.ResponseWriter, r *http.Request, method string, scope authn.Scope) bool {
	if r.Method != method {
		methodNotAllowed(w, r, method)
		return false
	}
	return h.requireScope(w, r, scope)
}

func (h *handler) serveSnapshots(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if h.requireScope(w, r, authn.ScopeSnapshotsRead) {
			h.listSnapshots(w, r)
		}
	case http.MethodPost:
		if h.requireScope(w, r, authn.ScopeSnapshotsWrite) {
			h.withIdempotency("snapshots:create", h.createSnapshot)(w, r)
		}
	default:
		methodNotAllowed(w, r, http.MethodGet, http.MethodPost)
	}
}

func (h *handler) serveSnapshotAction(w http.ResponseWriter, r *http.Request, id, action string) {
	var handle func(http.ResponseWriter, *http.Request, string)
	switch action {
	case "rows":
		handle = h.appendRows
	case "verify":
		handle = h.verifySnapshot
	case "delete":
		handle = h.deleteSnapshot
	case "publish":
		handle = h.publishSnapshot
	default:
		notFound(w, r)
		return
	}
	if h.allow(w, r, http.MethodPost, authn.ScopeSnapshotsWrite) {
		handle(w, r, id)
	}
}

func (h *handler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := observability.RequestIDFromContext(r.Context())
		if h.snapshots == nil || !h.configured {
			writeError(w, requestID, http.StatusServiceUnavailable, "internal_api_unconfigured", "DMP internal API is not configured")
			return
		}
		if isResolvePath(r.URL.Path) && !h.requireResolvePrincipal {
			// Sandbox profile: SSP calls resolve without a workload identity, so
			// the request is bound to this data plane's tenant instead. D-01
			// replaces this with mTLS caller authorization.
			next.ServeHTTP(w, r)
			return
		}
		principal, err := h.authenticatePrincipal(r)
		if err != nil {
			writeError(w, requestID, http.StatusUnauthorized, "unauthenticated", "valid bearer token required")
			return
		}
		if h.tenantID != "" && principal.Tenant != "" && principal.Tenant != h.tenantID {
			writeError(w, requestID, http.StatusForbidden, "tenant_mismatch", "credential is not bound to this tenant")
			return
		}
		next.ServeHTTP(w, r.WithContext(authn.WithPrincipal(r.Context(), principal)))
	})
}

func (h *handler) authenticatePrincipal(r *http.Request) (authn.Principal, error) {
	if h.authenticator == nil {
		return authn.Principal{}, fmt.Errorf("%w: DMP internal API is not configured", authn.ErrUnauthenticated)
	}
	return h.authenticator.Authenticate(r)
}

// requireScope enforces the route scope for authenticated callers.
func (h *handler) requireScope(w http.ResponseWriter, r *http.Request, scope authn.Scope) bool {
	principal, ok := authn.PrincipalFromContext(r.Context())
	if !ok {
		return true
	}
	if err := principal.Authorize(scope); err != nil {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusForbidden, "insufficient_scope",
			fmt.Sprintf("caller %q lacks scope %s", principal.Caller, scope))
		return false
	}
	return true
}

func isResolvePath(path string) bool {
	return strings.Trim(strings.TrimPrefix(path, "/internal/v1"), "/") == "audiences:resolve"
}

func (h *handler) createSnapshot(w http.ResponseWriter, r *http.Request) {
	var input snapshot.CreateJobInput
	if !decode(w, r, &input) {
		return
	}
	job, err := h.snapshots.CreateJob(r.Context(), input)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

func (h *handler) listSnapshots(w http.ResponseWriter, r *http.Request) {
	jobs, err := h.snapshots.ListJobs(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if jobs == nil {
		jobs = []snapshot.Job{}
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (h *handler) getSnapshot(w http.ResponseWriter, r *http.Request, id string) {
	job, err := h.snapshots.GetJob(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (h *handler) appendRows(w http.ResponseWriter, r *http.Request, id string) {
	var input struct {
		Rows []snapshot.MemberRow `json:"rows"`
	}
	if !decode(w, r, &input) {
		return
	}
	result, err := h.snapshots.AppendRows(r.Context(), id, input.Rows)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if h.metrics != nil {
		h.metrics.Import(result.StoredRows)
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *handler) verifySnapshot(w http.ResponseWriter, r *http.Request, id string) {
	job, err := h.snapshots.Verify(r.Context(), id)
	if err != nil {
		if errors.Is(err, snapshot.ErrVerification) {
			h.observeVerify("failed")
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"code":       "verification_failed",
				"message":    err.Error(),
				"request_id": observability.RequestIDFromContext(r.Context()),
				"job":        job,
			})
			return
		}
		if errors.Is(err, snapshot.ErrSealed) {
			h.observeVerify("sealed")
		}
		h.fail(w, r, err)
		return
	}
	h.observeVerifySuccess()
	writeJSON(w, http.StatusOK, job)
}

func (h *handler) publishSnapshot(w http.ResponseWriter, r *http.Request, id string) {
	job, err := h.snapshots.Publish(r.Context(), id)
	if err != nil {
		if errors.Is(err, snapshot.ErrVerification) {
			h.observePublish("verification_failed")
			writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusUnprocessableEntity, "verification_failed", err.Error())
			return
		}
		h.observePublish("error")
		h.fail(w, r, err)
		return
	}
	h.observePublish("published")
	writeJSON(w, http.StatusOK, job)
}

func (h *handler) listPublications(w http.ResponseWriter, r *http.Request) {
	publications, err := h.snapshots.ListCurrentPublications(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if publications == nil {
		publications = []snapshot.Publication{}
	}
	writeJSON(w, http.StatusOK, publications)
}

func (h *handler) deleteSnapshot(w http.ResponseWriter, r *http.Request, id string) {
	deleted, err := h.snapshots.DeleteSnapshot(r.Context(), id)
	if err != nil {
		if errors.Is(err, snapshot.ErrPublished) {
			writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusConflict, "invalid_state", "the serving snapshot cannot be deleted")
			return
		}
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshot_id": id, "deleted_rows": deleted})
}

func (h *handler) resolveAudience(w http.ResponseWriter, r *http.Request) {
	ctx, finishResolve := telemetry.Stage(r.Context(), "business", "dmp.audience.resolve")
	defer finishResolve()
	h.resolveRequest(w, r.WithContext(ctx))
}

func (h *handler) resolveRequest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	started := time.Now()
	var input snapshot.ResolveInput
	if !decode(w, r, &input) {
		return
	}
	input.RequestID = observability.RequestIDFromContext(r.Context())
	if err := input.Validate(); err != nil {
		h.fail(w, r, err)
		return
	}
	if !h.bindResolveTenant(w, r, &input) {
		return
	}
	telemetry.Payload(ctx, "resolve.request", map[string]any{
		"provider_id": input.ProviderID, "namespace": input.Namespace,
		"purposes": input.Purposes, "max_segments": input.MaxSegments,
		"request_id": input.RequestID, "requested_snapshot_id": input.SnapshotID,
		"subject_present": input.SubjectToken != "",
	})

	leaseID, err := revocation.NewID()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if h.logger.Enabled(r.Context(), slog.LevelDebug) {
		traceCtx, trace := observability.WithResolveTrace(ctx, leaseID)
		r = r.WithContext(traceCtx)
		defer trace.Log(traceCtx, h.logger)
	}
	if !h.admitResolve(r.Context(), w, r, input, leaseID, started) {
		return
	}
	h.resolveAdmitted(r.Context(), w, r, input, leaseID, started)
}

func (h *handler) admitResolve(ctx context.Context, w http.ResponseWriter, r *http.Request, input snapshot.ResolveInput, leaseID string, started time.Time) bool {
	if h.gate == nil {
		return true
	}
	gateCtx, finishGate := telemetry.Stage(ctx, "business", "dmp.resolve.admit")
	finish := observability.MeasureResolve(gateCtx, observability.ResolveAdmit)
	admitErr := h.gate.Admit(gateCtx, input.Namespace, input.SubjectToken, leaseID)
	finish()
	finishGate()
	switch err := admitErr; {
	case err == nil:
		h.observeGate("admitted")
	case errors.Is(err, gate.ErrSubjectDenied):
		// A revoked subject never reaches storage: answer with no audience.
		h.observeGate("denied")
		h.observeResolve("denied", 0, started)
		telemetry.Payload(ctx, "resolve.response", map[string]any{"status": "denied", "segment_count": 0, "segments": []snapshot.SegmentRef{}})
		writeJSON(w, http.StatusOK, snapshot.ResolveResult{
			RequestID: input.RequestID, ProviderID: input.ProviderID,
			Segments: []snapshot.SegmentRef{}, ResolvedAt: time.Now().UTC(),
		})
		return false
	default:
		h.observeGate("unavailable")
		h.observeResolve("unavailable", 0, started)
		telemetry.Payload(ctx, "resolve.response", map[string]any{"status": "admission_unavailable"})
		h.gateUnavailable(w, r, err)
		return false
	}
	return true
}

func (h *handler) resolveAdmitted(ctx context.Context, w http.ResponseWriter, r *http.Request, input snapshot.ResolveInput, leaseID string, started time.Time) {
	resolveCtx, finishSnapshot := telemetry.Stage(ctx, "business", "dmp.resolve.snapshot")
	result, resolveErr := h.snapshots.Resolve(resolveCtx, input)
	finishSnapshot()

	finalizeDenied := false
	if h.gate != nil {
		gateCtx, finishGate := telemetry.Stage(ctx, "business", "dmp.resolve.finalize")
		finish := observability.MeasureResolve(gateCtx, observability.ResolveFinalize)
		finalizeErr := h.gate.Finalize(gateCtx, input.Namespace, input.SubjectToken, leaseID)
		finish()
		finishGate()
		if resolveErr == nil && finalizeErr != nil {
			// The answer may only be released if the barrier still holds.
			if errors.Is(finalizeErr, gate.ErrSubjectDenied) {
				h.observeGate("finalize_denied")
				finalizeDenied = true
				result.Segments = []snapshot.SegmentRef{}
			} else {
				h.observeGate("finalize_unavailable")
				h.observeResolve("unavailable", 0, started)
				telemetry.Payload(ctx, "resolve.response", map[string]any{"status": "finalization_unavailable"})
				h.gateUnavailable(w, r, finalizeErr)
				return
			}
		}
	}

	h.writeResolveResult(ctx, w, r, result, resolveErr, finalizeDenied, started)
}

func (h *handler) writeResolveResult(ctx context.Context, w http.ResponseWriter, r *http.Request, result snapshot.ResolveResult, resolveErr error, finalizeDenied bool, started time.Time) {
	if resolveErr != nil {
		if errors.Is(resolveErr, snapshot.ErrNoPublication) {
			h.observeResolve("no_publication", 0, started)
			telemetry.Payload(ctx, "resolve.response", map[string]any{"status": "no_publication"})
			writeError(w, observability.RequestIDFromContext(ctx), http.StatusServiceUnavailable, "no_published_snapshot", "no published snapshot serves this provider/namespace")
			return
		}
		h.observeResolve("error", 0, started)
		telemetry.Payload(ctx, "resolve.response", map[string]any{"status": "store_error"})
		h.fail(w, r, resolveErr)
		return
	}
	if len(result.Segments) == 0 {
		h.observeResolve("empty", 0, started)
	} else {
		h.observeResolve("resolved", len(result.Segments), started)
	}
	status := "resolved"
	if len(result.Segments) == 0 {
		status = "empty"
	}
	if finalizeDenied {
		status = "denied"
	}
	segments := result.Segments
	if len(segments) > 32 {
		segments = segments[:32]
	}
	telemetry.Payload(ctx, "resolve.response", map[string]any{
		"status": status, "snapshot_id": result.SnapshotID, "provider_id": result.ProviderID,
		"segment_count": len(result.Segments), "segments": segments,
		"segments_truncated": len(segments) < len(result.Segments),
	})
	writeJSON(w, http.StatusOK, result)
}

// legacyTenantAlias is the symbolic tenant the sandbox SSP sends. It resolves to
// this data plane's tenant until D-01 binds tenants to workload identities.
const legacyTenantAlias = "tenant-default"

// bindResolveTenant requires an explicit tenant and refuses cross-tenant
// lookups, so a caller can never read another tenant's audience.
func (h *handler) bindResolveTenant(w http.ResponseWriter, r *http.Request, input *snapshot.ResolveInput) bool {
	if h.tenantID == "" {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusServiceUnavailable, "internal_api_unconfigured", "no tenant is bound to this data plane")
		return false
	}
	tenant := strings.TrimSpace(input.TenantID)
	if tenant == "" {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusBadRequest, "tenant_required", "tenant_id is required for audience resolution")
		return false
	}
	if tenant == legacyTenantAlias {
		tenant = h.tenantID
	}
	if tenant != h.tenantID {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusForbidden, "tenant_mismatch", "tenant_id does not match the tenant bound to this data plane")
		return false
	}
	input.TenantID = tenant
	return true
}

// observeRawIdentity counts refusals caused by a raw personal identifier so an
// attempted plaintext leak is alertable rather than just a 400.
func (h *handler) observeRawIdentity(err error) {
	if h.metrics == nil || !errors.Is(err, identity.ErrRawIdentity) {
		return
	}
	kind := "unknown"
	if classified, ok := identity.KindOf(err); ok {
		kind = string(classified)
	}
	h.metrics.RawIdentityRejected(kind)
}

func (h *handler) observeResolve(result string, segments int, started time.Time) {
	if h.metrics == nil {
		return
	}
	h.metrics.Resolve(result, segments, time.Since(started))
}

func (h *handler) observeVerify(result string) {
	if h.metrics == nil {
		return
	}
	h.metrics.Verify(result)
}

// observeVerifySuccess records a verification that matched the manifest.
func (h *handler) observeVerifySuccess() { h.observeVerify("verified") }

func (h *handler) observeRetention(result string, report retention.Report) {
	if h.metrics == nil {
		return
	}
	h.metrics.Retention(result, report.DeletedRows, report.PurgedSubjects, report.PendingPurges)
}

func (h *handler) observePublish(result string) {
	if h.metrics == nil {
		return
	}
	h.metrics.Publish(result)
}

func (h *handler) observeGate(result string) {
	if h.metrics == nil {
		return
	}
	h.metrics.GateAdmission(result)
}

func (h *handler) gateUnavailable(w http.ResponseWriter, r *http.Request, err error) {
	h.logger.Error("DMP deny gate unavailable", slog.String("request_id", observability.RequestIDFromContext(r.Context())), slog.Any("error", err))
	writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusServiceUnavailable, "policy_state_unavailable", "deny gate state is unavailable; refusing to return an audience")
}

func (h *handler) revokeIdentity(w http.ResponseWriter, r *http.Request) {
	if h.gate == nil || h.revocations == nil {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusServiceUnavailable, "internal_api_unconfigured", "DMP deny gate is not configured")
		return
	}
	var request revocation.Request
	if !decode(w, r, &request) {
		return
	}
	if err := request.Validate(); err != nil {
		h.fail(w, r, err)
		return
	}
	if request.RevocationID == "" {
		id, err := revocation.NewID()
		if err != nil {
			h.fail(w, r, err)
			return
		}
		request.RevocationID = id
	}
	request.ReasonCode = gate.NormalizeReason(request.ReasonCode)

	epoch, err := h.gate.Epoch(r.Context())
	if err != nil {
		h.gateUnavailable(w, r, err)
		return
	}

	if h.metrics != nil {
		h.metrics.Revocation(len(request.Tokens))
	}
	var registered uint64
	for _, token := range request.Tokens {
		count, denyErr := h.gate.Deny(r.Context(), request.Namespace, token.Token, request.ReasonCode)
		if denyErr != nil {
			// Some tokens may already be denied; that is safe. Nothing is
			// answered as completed while the barrier is uncertain.
			h.gateUnavailable(w, r, denyErr)
			return
		}
		registered += count
	}

	h.persistRevocation(w, r, request, epoch, registered)
}

func (h *handler) persistRevocation(w http.ResponseWriter, r *http.Request, request revocation.Request, epoch, registered uint64) {
	requestID := observability.RequestIDFromContext(r.Context())
	if err := h.revocations.Record(r.Context(), request); err != nil {
		h.logger.Error("DMP revocation tombstone could not be persisted",
			slog.String("request_id", requestID), slog.Any("error", err))
		h.fail(w, r, err)
		return
	}
	remaining, drainErr := h.waitForDrain(r.Context(), request)
	onlineStatus := revocation.OnlineDenied
	if drainErr != nil || remaining > 0 {
		onlineStatus = revocation.OnlinePending
	}

	status, statusErr := h.revocations.AppendStatus(r.Context(), revocation.Status{
		RevocationID:         request.RevocationID,
		StatusVersion:        0,
		OnlineStatus:         onlineStatus,
		PhysicalDeleteStatus: revocation.DeletePending,
		CoveredKeyVersions:   coveredKeyVersions(request),
		GateEpoch:            epoch,
		DrainedLookupCount:   registered,
	})
	response := map[string]any{
		"revocation_id":          request.RevocationID,
		"status":                 "pending",
		"online_status":          onlineStatus,
		"physical_delete_status": revocation.DeletePending,
		"gate_epoch":             epoch,
		"drained_lookup_count":   registered,
	}
	if onlineStatus == revocation.OnlineDenied {
		response["status"] = "completed"
	}
	if statusErr != nil {
		h.logger.Error("DMP revocation status could not be persisted",
			slog.String("request_id", requestID), slog.Any("error", statusErr))
		h.fail(w, r, statusErr)
		return
	}
	response["status_version"] = status.StatusVersion
	response["physical_delete_status"] = status.PhysicalDeleteStatus
	writeJSON(w, http.StatusAccepted, response)
}

// waitForDrain waits briefly for in-flight lookups to finish after the deny is
// set. It never blocks a revocation for longer than the bounded window.
func (h *handler) waitForDrain(ctx context.Context, request revocation.Request) (uint64, error) {
	deadline := time.Now().Add(1 * time.Second)
	var remaining uint64
	for {
		remaining = 0
		for _, token := range request.Tokens {
			count, err := h.gate.InFlight(ctx, request.Namespace, token.Token)
			if err != nil {
				return 0, err
			}
			remaining += count
		}
		if remaining == 0 || time.Now().After(deadline) {
			return remaining, nil
		}
		select {
		case <-ctx.Done():
			return remaining, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func coveredKeyVersions(request revocation.Request) []uint16 {
	seen := make(map[uint16]struct{}, len(request.Tokens))
	versions := make([]uint16, 0, len(request.Tokens))
	for _, token := range request.Tokens {
		if _, ok := seen[token.KeyVersion]; ok {
			continue
		}
		seen[token.KeyVersion] = struct{}{}
		versions = append(versions, token.KeyVersion)
	}
	return versions
}

func (h *handler) getRevocation(w http.ResponseWriter, r *http.Request, id string) {
	if h.revocations == nil {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusServiceUnavailable, "internal_api_unconfigured", "revocation store is not configured")
		return
	}
	status, err := h.revocations.LatestStatus(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *handler) listRevocations(w http.ResponseWriter, r *http.Request) {
	if h.revocations == nil {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusServiceUnavailable, "internal_api_unconfigured", "revocation store is not configured")
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > 200 {
			writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusBadRequest, "invalid_request", "limit must be between 1 and 200")
			return
		}
		limit = parsed
	}
	statuses, err := h.revocations.ListStatuses(r.Context(), limit)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if statuses == nil {
		statuses = []revocation.Status{}
	}
	writeJSON(w, http.StatusOK, statuses)
}

func (h *handler) runRetention(w http.ResponseWriter, r *http.Request) {
	if h.retention == nil {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusServiceUnavailable, "internal_api_unconfigured", "retention worker is not configured")
		return
	}
	report, err := h.retention.RunOnce(r.Context())
	if err != nil {
		if errors.Is(err, retention.ErrLeaderHeld) {
			h.observeRetention("skipped", retention.Report{})
			writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusConflict, "retention_in_progress", "另一实例正在执行 retention sweep，请稍后重试")
			return
		}
		h.observeRetention("error", retention.Report{})
		h.fail(w, r, err)
		return
	}
	h.observeRetention("ok", report)
	writeJSON(w, http.StatusOK, report)
}

func (h *handler) retentionPolicy(w http.ResponseWriter, r *http.Request) {
	if h.retention == nil {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusServiceUnavailable, "internal_api_unconfigured", "retention worker is not configured")
		return
	}
	policy := h.retention.Policy()
	writeJSON(w, http.StatusOK, map[string]any{
		"membership_retention_hours":   policy.MembershipRetention.Hours(),
		"event_retention_hours":        policy.EventRetention.Hours(),
		"physical_delete_sla_hours":    policy.PhysicalDeleteSLA.Hours(),
		"physical_delete_grace_hours":  policy.PhysicalDeleteGrace.Hours(),
		"membership_retention_ceiling": "92 days",
		"event_retention_ceiling":      "365 days",
		"physical_delete_sla_ceiling":  "30 days",
	})
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	h.observeRawIdentity(err)
	requestID := observability.RequestIDFromContext(r.Context())
	switch {
	case errors.Is(err, snapshot.ErrInvalidImport):
		writeError(w, requestID, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, snapshot.ErrJobNotFound):
		writeError(w, requestID, http.StatusNotFound, "not_found", "snapshot import job not found")
	case errors.Is(err, snapshot.ErrJobState):
		writeError(w, requestID, http.StatusConflict, "invalid_state", err.Error())
	case errors.Is(err, snapshot.ErrNotVerified):
		writeError(w, requestID, http.StatusConflict, "invalid_state", err.Error())
	case errors.Is(err, snapshot.ErrSealed):
		writeError(w, requestID, http.StatusConflict, "snapshot_sealed", "published snapshots are sealed and cannot be re-verified")
	case errors.Is(err, snapshot.ErrNoPublication):
		writeError(w, requestID, http.StatusNotFound, "not_found", "no published snapshot for this provider/namespace")
	case errors.Is(err, revocation.ErrInvalidRequest):
		writeError(w, requestID, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, revocation.ErrNotFound):
		writeError(w, requestID, http.StatusNotFound, "not_found", "revocation not found")
	case errors.Is(err, revocation.ErrStoreUnavailable):
		writeError(w, requestID, http.StatusServiceUnavailable, "dependency_unavailable", "revocation store is unavailable")
	case errors.Is(err, snapshot.ErrStoreUnavailable):
		h.logger.Error("DMP snapshot store unavailable", slog.String("request_id", requestID), slog.Any("error", err))
		writeError(w, requestID, http.StatusServiceUnavailable, "dependency_unavailable", "snapshot store is unavailable")
	default:
		h.logger.Error("DMP internal API request failed",
			slog.String("request_id", requestID), slog.String("path", r.URL.Path), slog.Any("error", err))
		writeError(w, requestID, http.StatusInternalServerError, "internal_error", "request could not be completed")
	}
}

func decode(w http.ResponseWriter, r *http.Request, destination any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		message := "request body is invalid"
		if !errors.Is(err, io.EOF) {
			message += ": " + err.Error()
		}
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusBadRequest, "invalid_request", message)
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusBadRequest, "invalid_request", "request body must contain exactly one JSON object")
		return false
	}
	return true
}

func notFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusNotFound, "not_found", "unknown internal API path")
}

func methodNotAllowed(w http.ResponseWriter, r *http.Request, allowed ...string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	writeError(w, observability.RequestIDFromContext(r.Context()), http.StatusMethodNotAllowed, "method_not_allowed", "internal API method is not supported")
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Warn("write DMP JSON response", "error", err)
	}
}

func writeError(w http.ResponseWriter, requestID string, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message, "request_id": requestID})
}
