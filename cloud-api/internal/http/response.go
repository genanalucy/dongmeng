package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"

	"github.com/jackc/pgx/v5/pgconn"
)

type errorResponse struct {
	Error     string `json:"error"`
	RequestID string `json:"request_id,omitempty"`
	// OperationID is set only when a history push was refused.
	OperationID string `json:"operation_id,omitempty"`
}

// internalError answers 500 and logs why, under the request id the client got.
// Only the kind of failure is logged: an error text may quote user data.
func internalError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil {
		slog.ErrorContext(r.Context(), "request failed", append([]any{"request_id", RequestIDFromContext(r.Context()), "route", routePattern(r)}, failureKind(err)...)...)
	}
	writeError(w, r, http.StatusInternalServerError, "internal_error")
}

func failureKind(err error) []any {
	var database *pgconn.PgError
	var network net.Error
	switch {
	case errors.As(err, &database):
		return []any{"kind", "database", "sqlstate", database.Code, "table", database.TableName, "constraint", database.ConstraintName}
	case errors.Is(err, context.DeadlineExceeded):
		return []any{"kind", "timeout"}
	case errors.As(err, &network):
		return []any{"kind", "network"}
	default:
		return []any{"kind", fmt.Sprintf("%T", err)}
	}
}

func writeJSON(w http.ResponseWriter, status int, value interface{}) {
	if failure, ok := value.(errorResponse); ok {
		if writer := loggedBy(w); writer != nil {
			writer.code = failure.Error
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code string) {
	writeJSON(w, status, errorResponse{Error: code, RequestID: RequestIDFromContext(r.Context())})
}
