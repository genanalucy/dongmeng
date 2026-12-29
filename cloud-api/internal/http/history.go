package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const historySyncPageSize = 100

// These are variables for the tests only.
var (
	// historyPushIdle ends an upload that makes no progress.
	historyPushIdle = 10 * time.Second
	// historyPushLimit ends one that never gets done: 1 MiB at 9 KB/s.
	historyPushLimit = 2 * time.Minute
)

// historyPushAnswer is how long the answer may take after the upload.
const historyPushAnswer = 15 * time.Second

// historyPushBody replaces the server's fixed timeouts, which a hundred
// sentences do not make over a throttled mobile link: the phone would send the
// same batch again and again. An upload may take as long as it keeps arriving.
type historyPushBody struct {
	io.ReadCloser
	controller *http.ResponseController
	end        time.Time
}

func (b historyPushBody) Read(out []byte) (int, error) {
	now := time.Now()
	if now.After(b.end) {
		return 0, os.ErrDeadlineExceeded
	}
	// Writers without deadlines (tests) report ErrNotSupported.
	_ = b.controller.SetReadDeadline(now.Add(historyPushIdle))
	_ = b.controller.SetWriteDeadline(now.Add(historyPushIdle + historyPushAnswer))
	return b.ReadCloser.Read(out)
}

type historyOperationRequest struct {
	OperationID string `json:"operation_id"`
	Kind        string `json:"kind"`
	SessionID   string `json:"session_id,omitempty"`
	TurnID      string `json:"turn_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	Payload     string `json:"payload,omitempty"`
}

func strictUUID(value string) (uuid.UUID, bool) {
	id, err := uuid.Parse(value)
	return id, err == nil && id != uuid.Nil && id.String() == value
}

func historyPayload(value string) ([]byte, bool) {
	decoded, err := base64.StdEncoding.DecodeString(value)
	return decoded, err == nil && len(decoded) > 0 && base64.StdEncoding.EncodeToString(decoded) == value
}

func (a api) historyPush(w http.ResponseWriter, r *http.Request) {
	if a.historyCipher == nil {
		writeError(w, r, http.StatusNotFound, "not_found")
		return
	}
	var request struct {
		Operations []historyOperationRequest `json:"operations"`
	}
	r.Body = historyPushBody{r.Body, http.NewResponseController(w), time.Now().Add(historyPushLimit)}
	err := decode(w, r, &request)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		// A stalled network, not a bad request: clients drop what is refused.
		writeError(w, r, http.StatusRequestTimeout, "request_timeout")
		return
	}
	if err != nil || len(request.Operations) < 1 || len(request.Operations) > historySyncPageSize {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	// A malformed operation is refused like any other: those before it count.
	operations := make([]domain.HistoryOperationParams, 0, len(request.Operations))
	var malformed error
	for _, operation := range request.Operations {
		params, err := a.historyOperationParams(p.id, operation)
		if err != nil {
			malformed = err
			break
		}
		operations = append(operations, params)
	}
	cursors := []int64{}
	err = nil
	if len(operations) > 0 {
		cursors, err = a.store.ApplyHistoryOperations(r.Context(), operations)
	}
	for _, operation := range operations[:len(cursors)] {
		if operation.Kind == domain.HistorySessionDelete {
			a.wakeRecordingCleaner()
			break
		}
	}
	if err == nil {
		err = malformed
	}
	if err != nil {
		historyPushError(w, r, err, request.Operations[len(cursors)].OperationID)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cursors": cursors})
}

// historyPushError names the operation that was refused. Those before it were
// applied; a client can drop one that will never be accepted instead of
// sending the whole batch again and again.
func historyPushError(w http.ResponseWriter, r *http.Request, err error, operationID string) {
	status, code := domainErrorCode(err)
	if _, ok := strictUUID(operationID); !ok || status == http.StatusUnauthorized || status >= http.StatusInternalServerError {
		domainError(w, r, err)
		return
	}
	writeJSON(w, status, errorResponse{Error: code, RequestID: RequestIDFromContext(r.Context()), OperationID: operationID})
}

// historyOperationParams checks one pushed operation and seals its content.
func (a api) historyOperationParams(user uuid.UUID, operation historyOperationRequest) (domain.HistoryOperationParams, error) {
	var none domain.HistoryOperationParams
	operationID, ok := strictUUID(operation.OperationID)
	if !ok {
		return none, domain.ErrInvalid
	}
	params := domain.HistoryOperationParams{OperationID: operationID, UserID: user, Kind: operation.Kind, Now: a.now().UTC()}
	projectKind := operation.Kind == domain.HistoryProjectUpsert || operation.Kind == domain.HistoryProjectDelete
	if projectKind {
		// Project operations name only a project.
		if operation.SessionID != "" || operation.TurnID != "" {
			return none, domain.ErrInvalid
		}
	} else {
		sessionID, ok := strictUUID(operation.SessionID)
		if !ok {
			return none, domain.ErrInvalid
		}
		params.SessionID = sessionID
	}
	if operation.ProjectID != "" {
		projectID, ok := strictUUID(operation.ProjectID)
		if !ok || !(projectKind || operation.Kind == domain.HistorySessionMove) {
			return none, domain.ErrInvalid
		}
		params.ProjectID = &projectID
	} else if projectKind {
		return none, domain.ErrInvalid
	}
	sessionID := params.SessionID
	switch operation.Kind {
	case "turn.upsert":
		turnID, ok := strictUUID(operation.TurnID)
		if !ok {
			return none, domain.ErrInvalid
		}
		plaintext, ok := historyPayload(operation.Payload)
		if !ok {
			return none, domain.ErrInvalid
		}
		nonce, ciphertext, err := a.historyCipher.SealTurn(user, sessionID, turnID, plaintext)
		if err != nil {
			return none, domain.ErrInvalid
		}
		params.TurnID, params.KeyVersion, params.Nonce, params.Ciphertext = &turnID, a.historyCipher.KeyVersion(), nonce, ciphertext
	case "session.delete":
		if operation.TurnID != "" || operation.Payload != "" {
			return none, domain.ErrInvalid
		}
	case "title.patch":
		if operation.TurnID != "" {
			return none, domain.ErrInvalid
		}
		plaintext, ok := historyPayload(operation.Payload)
		if !ok {
			return none, domain.ErrInvalid
		}
		// A deterministic UUID domain-separates title ciphertext from every
		// turn while retaining the same authenticated encryption primitive.
		titleID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("dngmeng-history-title:"+sessionID.String()))
		nonce, ciphertext, err := a.historyCipher.SealTurn(user, sessionID, titleID, plaintext)
		if err != nil {
			return none, domain.ErrInvalid
		}
		params.KeyVersion, params.TitleNonce, params.TitleCiphertext = a.historyCipher.KeyVersion(), nonce, ciphertext
	case domain.HistoryProjectUpsert:
		if operation.TurnID != "" {
			return none, domain.ErrInvalid
		}
		plaintext, ok := historyPayload(operation.Payload)
		if !ok {
			return none, domain.ErrInvalid
		}
		nonce, ciphertext, err := a.historyCipher.SealTurn(user, *params.ProjectID, historyProjectDocumentID(*params.ProjectID), plaintext)
		if err != nil {
			return none, domain.ErrInvalid
		}
		params.KeyVersion, params.Nonce, params.Ciphertext = a.historyCipher.KeyVersion(), nonce, ciphertext
	case domain.HistoryProjectDelete, domain.HistorySessionMove:
		if operation.TurnID != "" || operation.Payload != "" {
			return none, domain.ErrInvalid
		}
	default:
		return none, domain.ErrInvalid
	}
	return params, nil
}

// historyProjectDocumentID domain-separates a project's sealed document from
// every turn and title, like the title ID does.
func historyProjectDocumentID(project uuid.UUID) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("dngmeng-history-project:"+project.String()))
}

func historyCursor(r *http.Request) (int64, error) {
	value := r.URL.Query().Get("cursor")
	if value == "" {
		return 0, nil
	}
	if strings.TrimSpace(value) != value {
		return 0, domain.ErrInvalid
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return 0, domain.ErrInvalid
		}
	}
	return strconv.ParseInt(value, 10, 64)
}

func (a api) historyPull(w http.ResponseWriter, r *http.Request) {
	if a.historyCipher == nil {
		writeError(w, r, http.StatusNotFound, "not_found")
		return
	}
	query := r.URL.Query()
	for key, values := range query {
		if (key != "cursor" && key != "limit" && key != "projects") || len(values) != 1 {
			inputError(w, r)
			return
		}
	}
	cursor, err := historyCursor(r)
	if err != nil || cursor < 0 {
		inputError(w, r)
		return
	}
	if raw := query.Get("limit"); raw != "" && raw != strconv.Itoa(historySyncPageSize) {
		inputError(w, r)
		return
	}
	// Clients that understand projects opt in with projects=1. Older clients
	// expect every change to carry a session, so project-only changes are
	// skipped for them (the cursor still advances past them) and sessions
	// omit project_id.
	withProjects := false
	if raw, present := query["projects"]; present {
		if raw[0] != "1" {
			inputError(w, r)
			return
		}
		withProjects = true
	}
	p, _ := current(r)
	changes, err := a.store.ListHistoryChanges(r.Context(), p.id, cursor, historySyncPageSize)
	if err != nil {
		domainError(w, r, err)
		return
	}
	type changeResponse struct {
		Cursor  int64 `json:"cursor"`
		Session any   `json:"session,omitempty"`
		Turn    any   `json:"turn,omitempty"`
		Project any   `json:"project,omitempty"`
	}
	records, err := a.historyRecords(r.Context(), p.id, changes, withProjects)
	if err != nil {
		domainError(w, r, err)
		return
	}
	response := make([]changeResponse, 0, len(changes))
	next := cursor
	for _, change := range changes {
		next = change.Cursor
		item := changeResponse{Cursor: change.Cursor}
		if change.SessionID == uuid.Nil && !withProjects {
			continue
		}
		if change.SessionID != uuid.Nil {
			session, ok := records.sessions[change.SessionID]
			if !ok {
				domainError(w, r, domain.ErrNotFound)
				return
			}
			sessionResponse, err := historySessionResponse(a, session, p.id)
			if err != nil {
				internalError(w, r, err)
				return
			}
			if withProjects {
				sessionResponse["project_id"] = session.ProjectID
			}
			item.Session = sessionResponse
		}
		if change.ProjectID != nil && withProjects {
			project, ok := records.projects[*change.ProjectID]
			switch {
			case !ok && item.Session != nil:
				// Moving a deleted session is recorded as a no-op without
				// checking the destination, so the project may be unknown here.
				// The session is all there is to say; failing would stop this
				// client at the same cursor forever.
			case !ok:
				domainError(w, r, domain.ErrNotFound)
				return
			default:
				projectResponse, err := historyProjectResponse(a, project, p.id)
				if err != nil {
					internalError(w, r, err)
					return
				}
				item.Project = projectResponse
			}
		}
		if change.TurnID != nil {
			turn, ok := records.turns[*change.TurnID]
			if !ok {
				domainError(w, r, domain.ErrNotFound)
				return
			}
			turnResponse, err := historyTurnResponse(a, turn, p.id)
			if err != nil {
				internalError(w, r, err)
				return
			}
			item.Turn = turnResponse
		}
		response = append(response, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": response, "next_cursor": next, "has_more": len(changes) == historySyncPageSize})
}

type historyRecords struct {
	sessions map[uuid.UUID]domain.HistorySession
	turns    map[uuid.UUID]domain.EncryptedTurn
	projects map[uuid.UUID]domain.HistoryProject
}

// historyRecords loads everything one page of changes names with at most one
// query per kind, instead of up to three queries per change. Repeated ids are
// harmless: each record is returned once.
func (a api) historyRecords(ctx context.Context, user uuid.UUID, changes []domain.HistoryChange, withProjects bool) (historyRecords, error) {
	var sessions, turns, projects []uuid.UUID
	for _, change := range changes {
		if change.SessionID != uuid.Nil {
			sessions = append(sessions, change.SessionID)
		}
		if change.TurnID != nil {
			turns = append(turns, *change.TurnID)
		}
		if change.ProjectID != nil && withProjects {
			projects = append(projects, *change.ProjectID)
		}
	}
	var out historyRecords
	var err error
	if out.sessions, err = a.store.HistorySessionsIncludingDeleted(ctx, user, sessions); err != nil {
		return out, err
	}
	if out.turns, err = a.store.HistoryTurnsIncludingDeleted(ctx, user, turns); err != nil {
		return out, err
	}
	out.projects, err = a.store.HistoryProjectsIncludingDeleted(ctx, user, projects)
	return out, err
}

func historySessionResponse(a api, value domain.HistorySession, user uuid.UUID) (map[string]any, error) {
	out := map[string]any{"id": value.ID, "created_at": value.CreatedAt, "deleted_at": value.DeletedAt}
	if value.TitleUpdatedAt != nil && value.TitleKeyVersion != nil {
		titleID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("dngmeng-history-title:"+value.ID.String()))
		plaintext, err := a.historyCipher.OpenTurn(user, value.ID, titleID, *value.TitleKeyVersion, value.TitleNonce, value.TitleCiphertext)
		if err != nil {
			return nil, err
		}
		out["title"] = string(plaintext)
		out["title_updated_at"] = value.TitleUpdatedAt
	}
	return out, nil
}
func historyProjectResponse(a api, value domain.HistoryProject, user uuid.UUID) (map[string]any, error) {
	out := map[string]any{"id": value.ID, "created_at": value.CreatedAt, "updated_at": value.UpdatedAt, "deleted_at": value.DeletedAt}
	if value.Live() {
		plaintext, err := a.historyCipher.OpenTurn(user, value.ID, historyProjectDocumentID(value.ID), *value.KeyVersion, value.Nonce, value.Ciphertext)
		if err != nil {
			return nil, err
		}
		out["payload"] = base64.StdEncoding.EncodeToString(plaintext)
	}
	return out, nil
}
func historyTurnResponse(a api, value domain.EncryptedTurn, user uuid.UUID) (map[string]any, error) {
	out := map[string]any{"id": value.ID, "session_id": value.SessionID, "created_at": value.CreatedAt, "deleted_at": value.DeletedAt}
	if value.Live() {
		plaintext, err := a.historyCipher.OpenTurn(user, value.SessionID, value.ID, value.KeyVersion, value.Nonce, value.Ciphertext)
		if err != nil {
			return nil, err
		}
		out["payload"] = base64.StdEncoding.EncodeToString(plaintext)
	}
	return out, nil
}

func (a api) historyDelete(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	sessionID, ok := strictUUID(chi.URLParam(r, "sessionID"))
	if !ok {
		inputError(w, r)
		return
	}
	operationID, ok := strictUUID(r.Header.Get("Idempotency-Key"))
	if !ok {
		inputError(w, r)
		return
	}
	cursor, err := a.store.ApplyHistoryOperation(r.Context(), domain.HistoryOperationParams{OperationID: operationID, UserID: p.id, Kind: "session.delete", SessionID: sessionID, Now: a.now().UTC()})
	if err != nil {
		domainError(w, r, err)
		return
	}
	a.wakeRecordingCleaner()
	writeJSON(w, http.StatusOK, map[string]int64{"cursor": cursor})
}
func (a api) historyTitle(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	sessionID, ok := strictUUID(chi.URLParam(r, "sessionID"))
	if !ok {
		inputError(w, r)
		return
	}
	var request struct {
		OperationID string `json:"operation_id"`
		Title       string `json:"title"`
	}
	if decode(w, r, &request) != nil || request.Title == "" {
		inputError(w, r)
		return
	}
	operationID, ok := strictUUID(request.OperationID)
	if !ok {
		inputError(w, r)
		return
	}
	titleID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("dngmeng-history-title:"+sessionID.String()))
	nonce, ciphertext, err := a.historyCipher.SealTurn(p.id, sessionID, titleID, []byte(request.Title))
	if err != nil {
		inputError(w, r)
		return
	}
	cursor, err := a.store.ApplyHistoryOperation(r.Context(), domain.HistoryOperationParams{OperationID: operationID, UserID: p.id, Kind: "title.patch", SessionID: sessionID, KeyVersion: a.historyCipher.KeyVersion(), TitleNonce: nonce, TitleCiphertext: ciphertext, Now: a.now().UTC()})
	if err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"cursor": cursor})
}
func (a api) adminHistory(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	userID, ok := strictUUID(chi.URLParam(r, "userID"))
	if !ok {
		inputError(w, r)
		return
	}
	sessions, turns, err := a.store.AdminHistory(r.Context(), p.id, userID)
	if err != nil {
		domainError(w, r, err)
		return
	}
	outSessions := make([]map[string]any, 0, len(sessions))
	for _, session := range sessions {
		response, err := historySessionResponse(a, session, userID)
		if err != nil {
			internalError(w, r, err)
			return
		}
		outSessions = append(outSessions, response)
	}
	outTurns := make([]map[string]any, 0, len(turns))
	for _, turn := range turns {
		response, err := historyTurnResponse(a, turn, userID)
		if err != nil {
			internalError(w, r, err)
			return
		}
		outTurns = append(outTurns, response)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": outSessions, "turns": outTurns})
}
