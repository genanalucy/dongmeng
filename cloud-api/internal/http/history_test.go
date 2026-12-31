package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/historycrypto"
	"github.com/google/uuid"
)

type historyContractStore struct {
	*adminContractStore
	applied  []domain.HistoryOperationParams
	cursor   int64
	changes  []domain.HistoryChange
	sessions map[uuid.UUID]domain.HistorySession
	turns    map[uuid.UUID]domain.EncryptedTurn
	projects map[uuid.UUID]domain.HistoryProject
	err      error
	reads    int // record queries, to catch one query per change
}

func (s *historyContractStore) ApplyHistoryOperations(ctx context.Context, values []domain.HistoryOperationParams) ([]int64, error) {
	return applyEach(ctx, values, s.ApplyHistoryOperation)
}

// applyEach stops at the first refusal, like the real store.
func applyEach(ctx context.Context, values []domain.HistoryOperationParams, apply func(context.Context, domain.HistoryOperationParams) (int64, error)) ([]int64, error) {
	cursors := []int64{}
	for _, value := range values {
		cursor, err := apply(ctx, value)
		if err != nil {
			return cursors, err
		}
		cursors = append(cursors, cursor)
	}
	return cursors, nil
}

func (s *historyContractStore) ApplyHistoryOperation(_ context.Context, value domain.HistoryOperationParams) (int64, error) {
	if s.err != nil {
		return 0, s.err
	}
	for index, prior := range s.applied {
		if prior.OperationID == value.OperationID {
			return int64(index + 1), nil
		}
	}
	s.applied = append(s.applied, value)
	s.cursor++
	if value.Kind == "turn.upsert" {
		s.sessions[value.SessionID] = domain.HistorySession{ID: value.SessionID, UserID: value.UserID, CreatedAt: value.Now}
		s.turns[*value.TurnID] = domain.EncryptedTurn{ID: *value.TurnID, UserID: value.UserID, SessionID: value.SessionID, KeyVersion: value.KeyVersion, Nonce: value.Nonce, Ciphertext: value.Ciphertext, CreatedAt: value.Now}
		s.changes = append(s.changes, domain.HistoryChange{Cursor: s.cursor, SessionID: value.SessionID, TurnID: value.TurnID})
	}
	switch value.Kind {
	case domain.HistoryProjectUpsert:
		version := value.KeyVersion
		s.projects[*value.ProjectID] = domain.HistoryProject{ID: *value.ProjectID, UserID: value.UserID, KeyVersion: &version, Nonce: value.Nonce, Ciphertext: value.Ciphertext, CreatedAt: value.Now, UpdatedAt: value.Now}
		s.changes = append(s.changes, domain.HistoryChange{Cursor: s.cursor, ProjectID: value.ProjectID})
	case domain.HistoryProjectDelete:
		deleted := value.Now
		s.projects[*value.ProjectID] = domain.HistoryProject{ID: *value.ProjectID, UserID: value.UserID, CreatedAt: value.Now, UpdatedAt: value.Now, DeletedAt: &deleted}
		s.changes = append(s.changes, domain.HistoryChange{Cursor: s.cursor, ProjectID: value.ProjectID})
	case domain.HistorySessionMove:
		session := s.sessions[value.SessionID]
		session.ProjectID = value.ProjectID
		s.sessions[value.SessionID] = session
		s.changes = append(s.changes, domain.HistoryChange{Cursor: s.cursor, SessionID: value.SessionID, ProjectID: value.ProjectID})
	}
	return s.cursor, nil
}
func ownedHistory[T any](s *historyContractStore, records map[uuid.UUID]T, user uuid.UUID, ids []uuid.UUID, owner func(T) uuid.UUID) (map[uuid.UUID]T, error) {
	s.reads++
	out := map[uuid.UUID]T{}
	for _, id := range ids {
		if value, ok := records[id]; ok && owner(value) == user {
			out[id] = value
		}
	}
	return out, nil
}
func (s *historyContractStore) HistoryProjectsIncludingDeleted(_ context.Context, user uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]domain.HistoryProject, error) {
	return ownedHistory(s, s.projects, user, ids, func(value domain.HistoryProject) uuid.UUID { return value.UserID })
}
func (s *historyContractStore) ListHistoryChanges(_ context.Context, user uuid.UUID, after int64, _ int) ([]domain.HistoryChange, error) {
	out := []domain.HistoryChange{}
	for _, value := range s.changes {
		owner := s.sessions[value.SessionID].UserID
		if value.SessionID == uuid.Nil && value.ProjectID != nil {
			owner = s.projects[*value.ProjectID].UserID
		}
		if value.Cursor > after && owner == user {
			out = append(out, value)
		}
	}
	return out, nil
}
func (s *historyContractStore) HistorySessionsIncludingDeleted(_ context.Context, user uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]domain.HistorySession, error) {
	return ownedHistory(s, s.sessions, user, ids, func(value domain.HistorySession) uuid.UUID { return value.UserID })
}
func (s *historyContractStore) HistoryTurnsIncludingDeleted(_ context.Context, user uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]domain.EncryptedTurn, error) {
	return ownedHistory(s, s.turns, user, ids, func(value domain.EncryptedTurn) uuid.UUID { return value.UserID })
}
func (s *historyContractStore) AdminHistory(context.Context, uuid.UUID, uuid.UUID) ([]domain.HistorySession, []domain.EncryptedTurn, error) {
	return nil, nil, errors.New("not implemented")
}

func historyRouter(t *testing.T, store *historyContractStore) (http.Handler, auth.TokenIssuer, time.Time) {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	cipher, err := historycrypto.NewCipher(raw, 1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	issuer := auth.TokenIssuer{Issuer: "history-test", Audience: "history-client", SessionAudience: "history-agent", AccessSecret: bytes.Repeat([]byte("a"), 32), SessionSecret: bytes.Repeat([]byte("s"), 32)}
	return NewRouter(RouterOptions{Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000, HistoryEnabled: true}, Store: store, Tokens: issuer, HistoryCipher: cipher, Now: func() time.Time { return now }}), issuer, now
}
func historyToken(t *testing.T, issuer auth.TokenIssuer, user uuid.UUID, now time.Time) string {
	t.Helper()
	token, err := issuer.AccessToken(user, string(domain.RoleUser), time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	return token
}
func TestHistorySyncOwnerIsolationCursorAndIdempotency(t *testing.T) {
	store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}, sessions: map[uuid.UUID]domain.HistorySession{}, turns: map[uuid.UUID]domain.EncryptedTurn{}, projects: map[uuid.UUID]domain.HistoryProject{}}
	router, issuer, now := historyRouter(t, store)
	owner, other, session, turn, operation := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	body := `{"operations":[{"operation_id":"` + operation.String() + `","kind":"turn.upsert","session_id":"` + session.String() + `","turn_id":"` + turn.String() + `","payload":"` + base64.StdEncoding.EncodeToString([]byte("completed-only")) + `"}]}`
	push := func(token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/history/sync/push", bytes.NewBufferString(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	if response := push(historyToken(t, issuer, owner, now)); response.Code != http.StatusOK {
		t.Fatalf("owner push = %d %s", response.Code, response.Body.String())
	}
	if len(store.applied) != 1 || store.applied[0].UserID != owner || bytes.Equal(store.applied[0].Ciphertext, []byte("completed-only")) {
		t.Fatal("push did not encrypt and owner-scope payload")
	}
	if response := push(historyToken(t, issuer, owner, now)); response.Code != http.StatusOK || len(store.applied) != 1 {
		t.Fatalf("idempotent push = %d, operations=%d", response.Code, len(store.applied))
	}
	pull := func(token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/history/sync/pull?cursor=0", nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	if response := pull(historyToken(t, issuer, other, now)); response.Code != http.StatusOK || string(response.Body.Bytes()) != "{\"changes\":[],\"has_more\":false,\"next_cursor\":0}\n" {
		t.Fatalf("foreign pull = %d %s", response.Code, response.Body.String())
	}
	response := pull(historyToken(t, issuer, owner, now))
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(base64.StdEncoding.EncodeToString([]byte("completed-only")))) {
		t.Fatalf("owner pull = %d %s", response.Code, response.Body.String())
	}
	bad := httptest.NewRequest(http.MethodGet, "/api/v1/history/sync/pull?cursor=-1", nil)
	bad.Header.Set("Authorization", "Bearer "+historyToken(t, issuer, owner, now))
	badResponse := httptest.NewRecorder()
	router.ServeHTTP(badResponse, bad)
	if badResponse.Code != http.StatusBadRequest {
		t.Fatalf("negative cursor = %d", badResponse.Code)
	}
}
func TestHistoryRoutesAreAbsentWhenDisabled(t *testing.T) {
	router, _, _ := newAdminContractRouter(t, &adminContractStore{enabled: true})
	response := request(router, http.MethodGet, "/api/v1/history/sync/pull", "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("disabled history route = %d", response.Code)
	}
}
func TestHistoryLimitHasStableCloudError(t *testing.T) {
	store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}, sessions: map[uuid.UUID]domain.HistorySession{}, turns: map[uuid.UUID]domain.EncryptedTurn{}, err: domain.ErrHistoryLimitExceeded}
	router, issuer, now := historyRouter(t, store)
	body, _ := json.Marshal(map[string]any{"operations": []map[string]string{{"operation_id": uuid.NewString(), "kind": "session.delete", "session_id": uuid.NewString()}}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/history/sync/push", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+historyToken(t, issuer, uuid.New(), now))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusConflict || !bytes.Contains(response.Body.Bytes(), []byte("history_limit_exceeded")) {
		t.Fatalf("limit response = %d %s", response.Code, response.Body.String())
	}
}

func TestARefusedPushNamesTheOperation(t *testing.T) {
	good, bad := uuid.NewString(), uuid.NewString()
	for _, test := range []struct {
		name string
		err  error
		kind string
		want int
		id   string
	}{
		{"malformed operation", nil, "nonsense", http.StatusBadRequest, bad},
		{"deleted session", domain.ErrConflict, "session.delete", http.StatusConflict, good},
		{"server failure", errors.New("broken"), "session.delete", http.StatusInternalServerError, ""},
	} {
		store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}, sessions: map[uuid.UUID]domain.HistorySession{}, turns: map[uuid.UUID]domain.EncryptedTurn{}, err: test.err}
		router, issuer, now := historyRouter(t, store)
		body, _ := json.Marshal(map[string]any{"operations": []map[string]string{
			{"operation_id": good, "kind": "session.delete", "session_id": uuid.NewString()},
			{"operation_id": bad, "kind": test.kind, "session_id": uuid.NewString()},
		}})
		response := accountRequest(router, http.MethodPost, "/api/v1/history/sync/push", historyToken(t, issuer, uuid.New(), now), string(body))
		var answer errorResponse
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil || response.Code != test.want || answer.OperationID != test.id || answer.RequestID == "" {
			t.Errorf("%s = %d %s", test.name, response.Code, response.Body)
		}
		// What came before a malformed operation still counts.
		if test.err == nil && len(store.applied) != 1 {
			t.Errorf("%s applied %d operations", test.name, len(store.applied))
		}
	}
}

// Projects ride the sync stream: the document is sealed like a turn, sessions
// move into a project, and clients that did not opt in never see project-only
// changes or project_id (older clients require a session on every change).
func TestHistoryProjectsSyncAndStayInvisibleToOlderClients(t *testing.T) {
	store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}, sessions: map[uuid.UUID]domain.HistorySession{}, turns: map[uuid.UUID]domain.EncryptedTurn{}, projects: map[uuid.UUID]domain.HistoryProject{}}
	router, issuer, now := historyRouter(t, store)
	owner, session, turn, project := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	token := historyToken(t, issuer, owner, now)
	document := `{"name":"海防港 · 进口","color":"#C99A5B"}`
	send := func(method, target, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, bytes.NewBufferString(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	operations := []map[string]string{
		{"operation_id": uuid.NewString(), "kind": "turn.upsert", "session_id": session.String(), "turn_id": turn.String(), "payload": base64.StdEncoding.EncodeToString([]byte("turn"))},
		{"operation_id": uuid.NewString(), "kind": "project.upsert", "project_id": project.String(), "payload": base64.StdEncoding.EncodeToString([]byte(document))},
		{"operation_id": uuid.NewString(), "kind": "session.project", "session_id": session.String(), "project_id": project.String()},
	}
	body, _ := json.Marshal(map[string]any{"operations": operations})
	if response := send(http.MethodPost, "/api/v1/history/sync/push", string(body)); response.Code != http.StatusOK {
		t.Fatalf("push = %d %s", response.Code, response.Body.String())
	}
	if sealed := store.projects[project]; bytes.Contains(sealed.Ciphertext, []byte("海防港")) || sealed.KeyVersion == nil {
		t.Fatal("project document was not sealed")
	}

	type pullPage struct {
		Changes []struct {
			Cursor  int64          `json:"cursor"`
			Session map[string]any `json:"session"`
			Project map[string]any `json:"project"`
		} `json:"changes"`
		NextCursor int64 `json:"next_cursor"`
	}
	var page pullPage
	// A fresh value each time: encoding/json merges into maps it reuses.
	decodePage := func(response *httptest.ResponseRecorder, into *pullPage) error {
		*into = pullPage{}
		return json.Unmarshal(response.Body.Bytes(), into)
	}
	response := send(http.MethodGet, "/api/v1/history/sync/pull?cursor=0&projects=1", "")
	if response.Code != http.StatusOK {
		t.Fatalf("pull = %d %s", response.Code, response.Body.String())
	}
	if err := decodePage(response, &page); err != nil || len(page.Changes) != 3 || page.NextCursor != 3 {
		t.Fatalf("project pull = %s", response.Body.String())
	}
	if page.Changes[1].Session != nil || page.Changes[1].Project["payload"] != base64.StdEncoding.EncodeToString([]byte(document)) {
		t.Fatalf("project change = %#v", page.Changes[1])
	}
	if page.Changes[2].Session["project_id"] != project.String() || page.Changes[2].Project["id"] != project.String() {
		t.Fatalf("move change = %#v", page.Changes[2])
	}

	response = send(http.MethodGet, "/api/v1/history/sync/pull?cursor=0", "")
	if err := decodePage(response, &page); err != nil || len(page.Changes) != 2 || page.NextCursor != 3 {
		t.Fatalf("legacy pull = %s", response.Body.String())
	}
	for _, change := range page.Changes {
		if change.Session == nil || change.Project != nil {
			t.Fatalf("legacy change = %#v", change)
		}
		if _, present := change.Session["project_id"]; present {
			t.Fatalf("legacy session leaked project_id: %#v", change.Session)
		}
	}

	deleteBody, _ := json.Marshal(map[string]any{"operations": []map[string]string{{"operation_id": uuid.NewString(), "kind": "project.delete", "project_id": project.String()}}})
	if response := send(http.MethodPost, "/api/v1/history/sync/push", string(deleteBody)); response.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", response.Code, response.Body.String())
	}
	response = send(http.MethodGet, "/api/v1/history/sync/pull?cursor=3&projects=1", "")
	if err := decodePage(response, &page); err != nil || len(page.Changes) != 1 || page.Changes[0].Project["deleted_at"] == nil {
		t.Fatalf("delete pull = %s", response.Body.String())
	}
	if _, present := page.Changes[0].Project["payload"]; present {
		t.Fatal("deleted project still returned its document")
	}
}

// A full page is resolved with one query per kind and keeps its order and
// content, also when many changes share a session.
func TestHistoryPullLoadsAPageInBatches(t *testing.T) {
	store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}, sessions: map[uuid.UUID]domain.HistorySession{}, turns: map[uuid.UUID]domain.EncryptedTurn{}, projects: map[uuid.UUID]domain.HistoryProject{}}
	router, issuer, now := historyRouter(t, store)
	token := historyToken(t, issuer, uuid.New(), now)
	send := func(method, target string, body []byte) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	sessions := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	operations, turns := []map[string]string{}, []string{}
	for index := range historySyncPageSize {
		turns = append(turns, uuid.NewString())
		operations = append(operations, map[string]string{"operation_id": uuid.NewString(), "kind": "turn.upsert", "session_id": sessions[index%3].String(), "turn_id": turns[index], "payload": base64.StdEncoding.EncodeToString([]byte(turns[index]))})
	}
	body, _ := json.Marshal(map[string]any{"operations": operations})
	if response := send(http.MethodPost, "/api/v1/history/sync/push", body); response.Code != http.StatusOK {
		t.Fatalf("push = %d %s", response.Code, response.Body.String())
	}
	response := send(http.MethodGet, "/api/v1/history/sync/pull?cursor=0&projects=1", nil)
	var page struct {
		Changes []struct {
			Session struct{ ID string }          `json:"session"`
			Turn    struct{ ID, Payload string } `json:"turn"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Changes) != historySyncPageSize {
		t.Fatalf("pull = %d with %d changes (%v)", response.Code, len(page.Changes), err)
	}
	for index, change := range page.Changes {
		if change.Session.ID != sessions[index%3].String() || change.Turn.ID != turns[index] || change.Turn.Payload != operations[index]["payload"] {
			t.Fatalf("change %d = %+v", index, change)
		}
	}
	if store.reads > 3 {
		t.Fatalf("one page took %d record queries", store.reads)
	}
}

// The store accepts moving a deleted session into a project it has never seen.
// That change must not block every later pull.
func TestHistoryPullPassesAMoveIntoAnUnknownProject(t *testing.T) {
	owner, session, project := uuid.New(), uuid.New(), uuid.New()
	store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}, sessions: map[uuid.UUID]domain.HistorySession{}, turns: map[uuid.UUID]domain.EncryptedTurn{}, projects: map[uuid.UUID]domain.HistoryProject{}}
	router, issuer, now := historyRouter(t, store)
	store.sessions[session] = domain.HistorySession{ID: session, UserID: owner, CreatedAt: now, DeletedAt: &now}
	store.changes = []domain.HistoryChange{{Cursor: 1, SessionID: session, ProjectID: &project}, {Cursor: 2, SessionID: session}}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/history/sync/pull?cursor=0&projects=1", nil)
	request.Header.Set("Authorization", "Bearer "+historyToken(t, issuer, owner, now))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	var page struct {
		Changes []struct {
			Session map[string]any `json:"session"`
			Project map[string]any `json:"project"`
		} `json:"changes"`
		NextCursor int64 `json:"next_cursor"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || response.Code != http.StatusOK || len(page.Changes) != 2 || page.NextCursor != 2 {
		t.Fatalf("pull = %d %s", response.Code, response.Body.String())
	}
	if page.Changes[0].Session["deleted_at"] == nil || page.Changes[0].Project != nil {
		t.Fatalf("move change = %#v", page.Changes[0])
	}
}

func TestHistoryProjectOperationsRejectMalformedShapes(t *testing.T) {
	store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}, sessions: map[uuid.UUID]domain.HistorySession{}, turns: map[uuid.UUID]domain.EncryptedTurn{}, projects: map[uuid.UUID]domain.HistoryProject{}}
	router, issuer, now := historyRouter(t, store)
	token := historyToken(t, issuer, uuid.New(), now)
	payload := base64.StdEncoding.EncodeToString([]byte("{}"))
	for name, operation := range map[string]map[string]string{
		"upsert without project":    {"kind": "project.upsert", "payload": payload},
		"upsert without payload":    {"kind": "project.upsert", "project_id": uuid.NewString()},
		"upsert with session":       {"kind": "project.upsert", "project_id": uuid.NewString(), "session_id": uuid.NewString(), "payload": payload},
		"delete with payload":       {"kind": "project.delete", "project_id": uuid.NewString(), "payload": payload},
		"move without session":      {"kind": "session.project", "project_id": uuid.NewString()},
		"move with payload":         {"kind": "session.project", "session_id": uuid.NewString(), "payload": payload},
		"title with project":        {"kind": "title.patch", "session_id": uuid.NewString(), "project_id": uuid.NewString(), "payload": payload},
		"non-canonical project id":  {"kind": "project.delete", "project_id": strings.ToUpper(uuid.NewString())},
		"pull opt-in must be exact": nil,
	} {
		var response *httptest.ResponseRecorder
		if operation == nil {
			request := httptest.NewRequest(http.MethodGet, "/api/v1/history/sync/pull?cursor=0&projects=true", nil)
			request.Header.Set("Authorization", "Bearer "+token)
			response = httptest.NewRecorder()
			router.ServeHTTP(response, request)
		} else {
			operation["operation_id"] = uuid.NewString()
			body, _ := json.Marshal(map[string]any{"operations": []map[string]string{operation}})
			request := httptest.NewRequest(http.MethodPost, "/api/v1/history/sync/push", bytes.NewReader(body))
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("Content-Type", "application/json")
			response = httptest.NewRecorder()
			router.ServeHTTP(response, request)
		}
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, response.Code, response.Body.String())
		}
	}
	if len(store.applied) != 0 {
		t.Fatalf("malformed operations reached the store: %d", len(store.applied))
	}
}

// Clients stop sending what gets a 400, so an upload that stalls, or that
// trickles in without end, must not get one.
func TestHistoryPushThatStallsIsNotABadRequest(t *testing.T) {
	idle, limit := historyPushIdle, historyPushLimit
	defer func() { historyPushIdle, historyPushLimit = idle, limit }()
	historyPushIdle, historyPushLimit = 100*time.Millisecond, 400*time.Millisecond
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api{historyCipher: &historycrypto.Cipher{}}.historyPush(w, r)
	}))
	server.Config.ReadTimeout = 100 * time.Millisecond
	server.Start()
	defer server.Close()
	for name, trickles := range map[string]bool{"stalls": false, "trickles": true} {
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Write([]byte("POST / HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100000\r\n\r\n{\"operations\":["))
		if trickles {
			go func() {
				for range 200 {
					if _, err := conn.Write([]byte(" ")); err != nil {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
		}
		response, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusRequestTimeout {
			t.Fatalf("%s = %d", name, response.StatusCode)
		}
	}
}

// A hundred sentences over a throttled mobile link take longer than any other
// request may. The phone would send the same batch again, forever.
func TestHistoryPushKeepsASlowUpload(t *testing.T) {
	store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}, sessions: map[uuid.UUID]domain.HistorySession{}, turns: map[uuid.UUID]domain.EncryptedTurn{}, projects: map[uuid.UUID]domain.HistoryProject{}}
	router, issuer, now := historyRouter(t, store)
	server := httptest.NewUnstartedServer(router)
	server.Config.ReadTimeout, server.Config.WriteTimeout = 150*time.Millisecond, 200*time.Millisecond
	server.Start()
	defer server.Close()
	operations := make([]map[string]string, historySyncPageSize)
	for i := range operations {
		operations[i] = map[string]string{"operation_id": uuid.NewString(), "kind": "turn.upsert", "session_id": uuid.NewString(), "turn_id": uuid.NewString(), "payload": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("x"), 1200))}
	}
	body, _ := json.Marshal(map[string]any{"operations": operations})
	request, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/history/sync/push", slowReader{bytes.NewReader(body), 40 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	request.ContentLength = int64(len(body))
	request.Header.Set("Authorization", "Bearer "+historyToken(t, issuer, uuid.New(), now))
	request.Header.Set("Content-Type", "application/json")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || len(store.applied) != historySyncPageSize {
		t.Fatalf("slow push = %d, %d applied", response.StatusCode, len(store.applied))
	}
}
