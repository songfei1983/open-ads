package rbac

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// Attach only after authenticating a session. An unknown credential cannot
// select a tenant or name a principal for the audit trail.
type denialWriter struct {
	http.ResponseWriter
	db               *sql.DB
	request          uuid.UUID
	actor            Principal
	method, resource string
}

// Use a separate statement after the business transaction has ended. Never
// look up or persist a requested object on a denied request.
func (w *denialWriter) record(parent context.Context) {
	request := w.request
	if request == uuid.Nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 300*time.Millisecond)
	defer cancel()
	if w.db != nil {
		event := uuid.New()
		_, err := w.db.ExecContext(ctx, `INSERT INTO audit_event(tenant_id,id,actor_id,request_id,action_name,resource_type,resource_id,policy_version,outcome,change_kind,occurred_at)
 VALUES (?,?,?,?,?,?,?,1,'deny','none',UTC_TIMESTAMP(6))`, w.actor.Tenant[:], event[:], w.actor.Actor[:], request[:], w.method+".denied", w.resource, make([]byte, 16))
		if err == nil {
			return
		}
	}
	slog.Warn("identity denial audit unavailable", "request_id", request.String())
}
