package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/historycrypto"
	"github.com/dngmeng/cloud-api/internal/recordings"
	"github.com/google/uuid"
)

type fakeRecording struct {
	domain.Recording
	stored, deleted, removed bool
}

// recordingContractStore follows the domain.RecordingStore contract in memory;
// the SQL is covered by the PostgreSQL integration tests.
type recordingContractStore struct {
	*adminContractStore
	rows            map[uuid.UUID]*fakeRecording
	deletedSessions map[uuid.UUID]bool
	beforeComplete  func()
	afterLookup     func()
	completeErr     error
}

func (s *recordingContractStore) find(user, session, recording uuid.UUID) *fakeRecording {
	for _, row := range s.rows {
		if row.stored && row.UserID == user && row.SessionID == session && row.RecordingID == recording {
			return row
		}
	}
	return nil
}

func (s *recordingContractStore) BeginRecording(_ context.Context, x domain.Recording, userMaxBytes int64) (domain.Recording, bool, error) {
	if s.deletedSessions[x.SessionID] {
		return domain.Recording{}, false, domain.ErrConflict
	}
	if row := s.find(x.UserID, x.SessionID, x.RecordingID); row != nil {
		if row.deleted {
			return domain.Recording{}, false, domain.ErrConflict
		}
		return row.Recording, false, nil
	}
	total := x.SizeBytes
	for _, row := range s.rows {
		if row.UserID == x.UserID && !row.deleted {
			total += row.SizeBytes
		}
	}
	if total > userMaxBytes {
		return domain.Recording{}, false, domain.ErrRecordingLimitExceeded
	}
	s.rows[x.ID] = &fakeRecording{Recording: x}
	return x, true, nil
}

func (s *recordingContractStore) CompleteRecording(_ context.Context, user, id uuid.UUID, mac []byte, _ time.Time) (domain.Recording, bool, error) {
	if s.beforeComplete != nil {
		s.beforeComplete()
	}
	if s.completeErr != nil {
		return domain.Recording{}, false, s.completeErr
	}
	row := s.rows[id]
	if row == nil || row.UserID != user {
		return domain.Recording{}, false, domain.ErrNotFound
	}
	if s.deletedSessions[row.SessionID] {
		return domain.Recording{}, false, domain.ErrConflict
	}
	if winner := s.find(user, row.SessionID, row.RecordingID); winner != nil {
		return winner.Recording, false, nil
	}
	row.ContentMAC, row.stored = mac, true
	return row.Recording, true, nil
}

func (s *recordingContractStore) ListRecordings(_ context.Context, user, session uuid.UUID) ([]domain.Recording, error) {
	out := []domain.Recording{}
	for _, row := range s.rows {
		if row.stored && !row.deleted && row.UserID == user && row.SessionID == session {
			out = append(out, row.Recording)
		}
	}
	return out, nil
}

func (s *recordingContractStore) RecordingByClientID(_ context.Context, user, session, recording uuid.UUID) (domain.Recording, error) {
	row := s.find(user, session, recording)
	if row == nil || row.deleted {
		return domain.Recording{}, domain.ErrNotFound
	}
	if s.afterLookup != nil {
		s.afterLookup()
	}
	return row.Recording, nil
}

func (s *recordingContractStore) DeleteRecording(_ context.Context, user, session, recording uuid.UUID, _ time.Time) error {
	row := s.find(user, session, recording)
	if row == nil {
		return domain.ErrNotFound
	}
	row.deleted = true
	return nil
}

func (s *recordingContractStore) RemovableRecordings(context.Context, time.Time, uuid.UUID, int) ([]uuid.UUID, error) {
	out := []uuid.UUID{}
	for id, row := range s.rows {
		if row.deleted && !row.removed {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *recordingContractStore) RecordingFileRemoved(_ context.Context, id uuid.UUID, _ time.Time) error {
	if row := s.rows[id]; row != nil && !row.stored {
		delete(s.rows, id)
	} else if row != nil && row.deleted {
		row.removed = true
	}
	return nil
}

func (s *recordingContractStore) ApplyHistoryOperations(ctx context.Context, values []domain.HistoryOperationParams) ([]int64, error) {
	return applyEach(ctx, values, s.ApplyHistoryOperation)
}

func (s *recordingContractStore) ApplyHistoryOperation(_ context.Context, x domain.HistoryOperationParams) (int64, error) {
	s.deletedSessions[x.SessionID] = true
	for _, row := range s.rows {
		if row.stored && row.UserID == x.UserID && row.SessionID == x.SessionID {
			row.deleted = true
		}
	}
	return 1, nil
}

type recordingFixture struct {
	t       *testing.T
	store   *recordingContractStore
	router  http.Handler
	cleaner *recordings.Cleaner
	dir     string
	issuer  auth.TokenIssuer
	now     time.Time
}

const (
	testRecordingMaxBytes     = 200_000
	testRecordingUserMaxBytes = 300_000
)

func newRecordingFixture(t *testing.T) *recordingFixture {
	t.Helper()
	root := make([]byte, 32)
	if _, err := rand.Read(root); err != nil {
		t.Fatal(err)
	}
	cipher, err := historycrypto.NewCipher(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	f := &recordingFixture{t: t, dir: t.TempDir(), now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		store:  &recordingContractStore{adminContractStore: &adminContractStore{enabled: true}, rows: map[uuid.UUID]*fakeRecording{}, deletedSessions: map[uuid.UUID]bool{}},
		issuer: auth.TokenIssuer{Issuer: "recording-test", Audience: "recording-client", SessionAudience: "recording-agent", AccessSecret: bytes.Repeat([]byte("a"), 32), SessionSecret: bytes.Repeat([]byte("s"), 32)}}
	files, err := recordings.NewFiles(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	f.cleaner = recordings.NewCleaner(f.store, files, logger)
	f.router = NewRouter(RouterOptions{
		Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000, HistoryEnabled: true, RecordingsEnabled: true, RecordingsMaxBytes: testRecordingMaxBytes, RecordingsUserMaxBytes: testRecordingUserMaxBytes},
		Store:  f.store, Tokens: f.issuer, HistoryCipher: cipher, Logger: logger, Now: func() time.Time { return f.now },
		Recordings: &RecordingOptions{Blobs: files, Cleaner: f.cleaner},
	})
	return f
}

// m4a returns distinct bytes that start like an MP4 file.
func m4a(t *testing.T, size int) []byte {
	t.Helper()
	audio := make([]byte, size)
	if _, err := rand.Read(audio); err != nil {
		t.Fatal(err)
	}
	copy(audio, "\x00\x00\x00\x1cftypM4A ")
	return audio
}

func recordingURL(session, recording uuid.UUID) string {
	return "/api/v1/history/sessions/" + session.String() + "/recordings/" + recording.String()
}

func (f *recordingFixture) request(method, target string, user uuid.UUID, body io.Reader) *http.Request {
	request := httptest.NewRequest(method, target, body)
	request.Header.Set("Authorization", "Bearer "+historyToken(f.t, f.issuer, user, f.now))
	return request
}

func (f *recordingFixture) uploadRequest(user, session, recording uuid.UUID, audio []byte) *http.Request {
	request := f.request(http.MethodPut, recordingURL(session, recording), user, bytes.NewReader(audio))
	request.Header.Set("Content-Type", "audio/mp4")
	request.Header.Set("X-LiveTrans-Recording-Started-At", "2026-01-02T11:00:00+08:00")
	request.Header.Set("X-LiveTrans-Recording-Duration-Ms", "61500")
	return request
}

func (f *recordingFixture) send(request *http.Request) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	f.router.ServeHTTP(response, request)
	return response
}

func (f *recordingFixture) expect(response *httptest.ResponseRecorder, status int, code string) {
	f.t.Helper()
	if response.Code != status || (code != "" && !strings.Contains(response.Body.String(), `"error":"`+code+`"`)) {
		f.t.Fatalf("response = %d %.200s, want %d %s", response.Code, response.Body.String(), status, code)
	}
}

func (f *recordingFixture) files() []string {
	f.t.Helper()
	names, err := filepath.Glob(filepath.Join(f.dir, "*"))
	if err != nil {
		f.t.Fatal(err)
	}
	return names
}

func TestRecordingUploadListDownloadDelete(t *testing.T) {
	f := newRecordingFixture(t)
	owner, session, recording := uuid.New(), uuid.New(), uuid.New()
	audio := m4a(t, 150_000)
	response := f.send(f.uploadRequest(owner, session, recording, audio))
	f.expect(response, http.StatusCreated, "")
	want := map[string]any{"recording_id": recording.String(), "session_id": session.String(), "size_bytes": 150000.0, "duration_ms": 61500.0, "content_type": "audio/mp4", "started_at": "2026-01-02T03:00:00Z", "created_at": "2026-01-02T03:04:05Z"}
	check := func(got map[string]any) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("recording = %v", got)
		}
		for key, value := range want {
			if got[key] != value {
				t.Fatalf("%s = %v, want %v", key, got[key], value)
			}
		}
	}
	var created map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	check(created)

	files := f.files()
	if len(files) != 1 || strings.Contains(files[0], recording.String()) || strings.Contains(files[0], session.String()) {
		t.Fatalf("files = %v, want one named by a server id", files)
	}
	if sealed, err := os.ReadFile(files[0]); err != nil || bytes.Contains(sealed, []byte("ftyp")) || bytes.Contains(sealed, audio[1000:1032]) {
		t.Fatalf("audio is not encrypted at rest (%v)", err)
	}

	var list struct {
		Recordings []map[string]any `json:"recordings"`
	}
	response = f.send(f.request(http.MethodGet, "/api/v1/history/sessions/"+session.String()+"/recordings", owner, nil))
	f.expect(response, http.StatusOK, "")
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil || len(list.Recordings) != 1 {
		t.Fatalf("list = %s", response.Body.String())
	}
	check(list.Recordings[0])

	response = f.send(f.request(http.MethodGet, recordingURL(session, recording), owner, nil))
	f.expect(response, http.StatusOK, "")
	if response.Header().Get("Content-Type") != "audio/mp4" || response.Header().Get("Content-Length") != "150000" || !bytes.Equal(response.Body.Bytes(), audio) {
		t.Fatalf("download headers = %v, %d bytes", response.Header(), response.Body.Len())
	}

	for range 2 { // a repeated delete succeeds
		f.expect(f.send(f.request(http.MethodDelete, recordingURL(session, recording), owner, nil)), http.StatusNoContent, "")
	}
	f.cleaner.Clean(context.Background(), f.now)
	if files := f.files(); len(files) != 0 {
		t.Fatalf("deleted recording left %v", files)
	}
	f.expect(f.send(f.request(http.MethodGet, recordingURL(session, recording), owner, nil)), http.StatusNotFound, "not_found")
	// A stale upload cannot bring it back.
	f.expect(f.send(f.uploadRequest(owner, session, recording, audio)), http.StatusConflict, "conflict")
}

func TestRecordingsAreOwnerScoped(t *testing.T) {
	f := newRecordingFixture(t)
	owner, other, session, recording := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	audio := m4a(t, 1000)
	f.expect(f.send(f.uploadRequest(owner, session, recording, audio)), http.StatusCreated, "")
	f.expect(f.send(f.request(http.MethodGet, recordingURL(session, recording), other, nil)), http.StatusNotFound, "not_found")
	f.expect(f.send(f.request(http.MethodDelete, recordingURL(session, recording), other, nil)), http.StatusNotFound, "not_found")
	response := f.send(f.request(http.MethodGet, "/api/v1/history/sessions/"+session.String()+"/recordings", other, nil))
	if response.Code != http.StatusOK || response.Body.String() != "{\"recordings\":[]}\n" {
		t.Fatalf("foreign list = %d %s", response.Code, response.Body.String())
	}
	anonymous := f.uploadRequest(owner, session, uuid.New(), audio)
	anonymous.Header.Del("Authorization")
	f.expect(f.send(anonymous), http.StatusUnauthorized, "unauthorized")
	response = f.send(f.request(http.MethodGet, recordingURL(session, recording), owner, nil))
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), audio) {
		t.Fatalf("owner download after foreign requests = %d", response.Code)
	}
}

func TestRecordingUploadIsIdempotentPerContent(t *testing.T) {
	f := newRecordingFixture(t)
	owner, session, recording := uuid.New(), uuid.New(), uuid.New()
	audio := m4a(t, 100_000)
	first := f.send(f.uploadRequest(owner, session, recording, audio))
	f.expect(first, http.StatusCreated, "")
	again := f.send(f.uploadRequest(owner, session, recording, audio))
	f.expect(again, http.StatusOK, "")
	if first.Body.String() != again.Body.String() {
		t.Fatalf("repeat = %s, want %s", again.Body.String(), first.Body.String())
	}
	sameLength := bytes.Clone(audio)
	sameLength[50_000] ^= 1
	f.expect(f.send(f.uploadRequest(owner, session, recording, sameLength)), http.StatusConflict, "conflict")
	f.expect(f.send(f.uploadRequest(owner, session, recording, audio[:90_000])), http.StatusConflict, "conflict")
	if len(f.store.rows) != 1 || len(f.files()) != 1 {
		t.Fatalf("rows=%d files=%d", len(f.store.rows), len(f.files()))
	}
	// The same recording id under another session is another recording.
	f.expect(f.send(f.uploadRequest(owner, uuid.New(), recording, audio)), http.StatusCreated, "")
}

func TestConcurrentUploadOfOneRecordingStoresItOnce(t *testing.T) {
	f := newRecordingFixture(t)
	owner, session, recording := uuid.New(), uuid.New(), uuid.New()
	audio := m4a(t, 1000)
	f.store.beforeComplete = func() {
		f.store.beforeComplete = nil
		f.expect(f.send(f.uploadRequest(owner, session, recording, audio)), http.StatusCreated, "")
	}
	f.expect(f.send(f.uploadRequest(owner, session, recording, audio)), http.StatusOK, "")
	if len(f.store.rows) != 1 || len(f.files()) != 1 {
		t.Fatalf("rows=%d files=%d", len(f.store.rows), len(f.files()))
	}
}

func TestRecordingUploadRejectsBadRequestsWithoutLeftovers(t *testing.T) {
	audio := func(t *testing.T) []byte { return m4a(t, 1000) }
	for name, test := range map[string]struct {
		change func(*http.Request)
		status int
		code   string
	}{
		"json type":         {func(r *http.Request) { r.Header.Set("Content-Type", "application/json") }, 415, "unsupported_media_type"},
		"other audio":       {func(r *http.Request) { r.Header.Set("Content-Type", "audio/mpeg") }, 415, "unsupported_media_type"},
		"no type":           {func(r *http.Request) { r.Header.Del("Content-Type") }, 415, "unsupported_media_type"},
		"mislabelled bytes": {func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(strings.Repeat("x", 1000))) }, 415, "unsupported_media_type"},
		"tiny body": {func(r *http.Request) {
			r.Body, r.ContentLength = io.NopCloser(strings.NewReader("ftyp")), 4
		}, 415, "unsupported_media_type"},
		"no start time": {func(r *http.Request) { r.Header.Del("X-LiveTrans-Recording-Started-At") }, 400, "invalid_request"},
		"bad duration":  {func(r *http.Request) { r.Header.Set("X-LiveTrans-Recording-Duration-Ms", "0") }, 400, "invalid_request"},
		"chunked":       {func(r *http.Request) { r.ContentLength = -1 }, 411, "length_required"},
		"empty":         {func(r *http.Request) { r.Body, r.ContentLength = http.NoBody, 0 }, 400, "invalid_request"},
		"body shorter":  {func(r *http.Request) { r.ContentLength = 1001 }, 400, "invalid_request"},
		"body longer":   {func(r *http.Request) { r.ContentLength = 999 }, 400, "invalid_request"},
		"connection dropped": {func(r *http.Request) {
			r.Body = io.NopCloser(io.MultiReader(io.LimitReader(r.Body, 500), brokenReader{}))
		}, 400, "invalid_request"},
		// Its own time zone moves it out of the years an answer can carry.
		"started after year 9999": {func(r *http.Request) {
			r.Header.Set("X-LiveTrans-Recording-Started-At", "9999-12-31T23:00:00-08:00")
		}, 400, "invalid_request"},
		"started before year 0": {func(r *http.Request) {
			r.Header.Set("X-LiveTrans-Recording-Started-At", "0000-01-01T00:00:00+08:00")
		}, 400, "invalid_request"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRecordingFixture(t)
			request := f.uploadRequest(uuid.New(), uuid.New(), uuid.New(), audio(t))
			test.change(request)
			f.expect(f.send(request), test.status, test.code)
			if len(f.store.rows) != 0 || len(f.files()) != 0 {
				t.Fatalf("rows=%d files=%v", len(f.store.rows), f.files())
			}
		})
	}
	f := newRecordingFixture(t)
	for _, id := range []string{"not-a-uuid", "..%2F..%2Fetc", strings.ToUpper(uuid.NewString()), uuid.Nil.String()} {
		request := f.uploadRequest(uuid.New(), uuid.New(), uuid.New(), audio(t))
		request.URL.Path = "/api/v1/history/sessions/" + uuid.NewString() + "/recordings/" + id
		f.expect(f.send(request), http.StatusBadRequest, "invalid_request")
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestRecordingLimits(t *testing.T) {
	f := newRecordingFixture(t)
	owner, session, kept := uuid.New(), uuid.New(), uuid.New()
	f.expect(f.send(f.uploadRequest(owner, session, uuid.New(), m4a(t, testRecordingMaxBytes+1))), http.StatusRequestEntityTooLarge, "recording_too_large")
	audio := m4a(t, testRecordingMaxBytes)
	f.expect(f.send(f.uploadRequest(owner, session, kept, audio)), http.StatusCreated, "")
	f.expect(f.send(f.uploadRequest(owner, session, uuid.New(), m4a(t, 100_001))), http.StatusConflict, "recording_limit_exceeded")
	// At the cap: a repeat still succeeds and other users are unaffected.
	f.expect(f.send(f.uploadRequest(owner, session, uuid.New(), m4a(t, 100_000))), http.StatusCreated, "")
	f.expect(f.send(f.uploadRequest(owner, session, kept, audio)), http.StatusOK, "")
	f.expect(f.send(f.uploadRequest(uuid.New(), session, uuid.New(), m4a(t, 1000))), http.StatusCreated, "")
	// Deleting frees space.
	f.expect(f.send(f.request(http.MethodDelete, recordingURL(session, kept), owner, nil)), http.StatusNoContent, "")
	f.expect(f.send(f.uploadRequest(owner, session, uuid.New(), m4a(t, 1000))), http.StatusCreated, "")
}

func TestSessionDeletionRemovesRecordingsAndRefusesLateUploads(t *testing.T) {
	f := newRecordingFixture(t)
	owner, session := uuid.New(), uuid.New()
	f.expect(f.send(f.uploadRequest(owner, session, uuid.New(), m4a(t, 1000))), http.StatusCreated, "")
	remove := func() {
		request := f.request(http.MethodDelete, "/api/v1/history/sessions/"+session.String(), owner, nil)
		request.Header.Set("Idempotency-Key", uuid.NewString())
		f.expect(f.send(request), http.StatusOK, "")
	}
	// The session is deleted while a second upload is still arriving.
	f.store.beforeComplete = remove
	f.expect(f.send(f.uploadRequest(owner, session, uuid.New(), m4a(t, 1000))), http.StatusConflict, "conflict")
	f.cleaner.Clean(context.Background(), f.now)
	if files := f.files(); len(files) != 0 {
		t.Fatalf("session deletion left %v", files)
	}
	f.store.beforeComplete = nil
	f.expect(f.send(f.uploadRequest(owner, session, uuid.New(), m4a(t, 1000))), http.StatusConflict, "conflict")
}

// An unknown commit outcome must not remove a file a stored row may name.
func TestUncertainCompletionKeepsTheFileForItsRow(t *testing.T) {
	f := newRecordingFixture(t)
	f.store.completeErr = context.DeadlineExceeded
	f.expect(f.send(f.uploadRequest(uuid.New(), uuid.New(), uuid.New(), m4a(t, 1000))), http.StatusInternalServerError, "internal_error")
	if len(f.store.rows) != 1 || len(f.files()) != 1 {
		t.Fatalf("rows=%d files=%d", len(f.store.rows), len(f.files()))
	}
}

// A download that loses the race against a delete is a missing recording; a
// file missing under a live recording stays a server error.
func TestDownloadRacingDeleteIsNotFound(t *testing.T) {
	f := newRecordingFixture(t)
	owner, session, recording := uuid.New(), uuid.New(), uuid.New()
	f.expect(f.send(f.uploadRequest(owner, session, recording, m4a(t, 1000))), http.StatusCreated, "")
	f.store.afterLookup = func() {
		f.store.afterLookup = nil
		f.expect(f.send(f.request(http.MethodDelete, recordingURL(session, recording), owner, nil)), http.StatusNoContent, "")
		f.cleaner.Clean(context.Background(), f.now)
	}
	f.expect(f.send(f.request(http.MethodGet, recordingURL(session, recording), owner, nil)), http.StatusNotFound, "not_found")

	lost := uuid.New()
	f.expect(f.send(f.uploadRequest(owner, session, lost, m4a(t, 1000))), http.StatusCreated, "")
	for _, path := range f.files() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	f.expect(f.send(f.request(http.MethodGet, recordingURL(session, lost), owner, nil)), http.StatusInternalServerError, "internal_error")
}

func TestRecordingRoutesAreAbsentWhenDisabled(t *testing.T) {
	store := &historyContractStore{adminContractStore: &adminContractStore{enabled: true}}
	router, issuer, now := historyRouter(t, store)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		request := httptest.NewRequest(method, recordingURL(uuid.New(), uuid.New()), nil)
		request.Header.Set("Authorization", "Bearer "+historyToken(t, issuer, uuid.New(), now))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Errorf("%s = %d", method, response.Code)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/history/sessions/"+uuid.NewString()+"/recordings", nil)
	request.Header.Set("Authorization", "Bearer "+historyToken(t, issuer, uuid.New(), now))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Errorf("list = %d", response.Code)
	}
}

type slowReader struct {
	io.Reader
	pause time.Duration
}

func (r slowReader) Read(out []byte) (int, error) {
	time.Sleep(r.pause)
	return r.Reader.Read(out[:min(len(out), 10_000)])
}

// Over a real connection: transfers outlive the server's short fixed timeouts,
// and a damaged file ends as a failed download, not a short success.
func TestRecordingTransfersOverHTTP(t *testing.T) {
	f := newRecordingFixture(t)
	server := httptest.NewUnstartedServer(f.router)
	server.Config.ReadTimeout, server.Config.WriteTimeout = 150*time.Millisecond, 150*time.Millisecond
	server.Start()
	defer server.Close()
	owner, session, recording := uuid.New(), uuid.New(), uuid.New()
	audio := m4a(t, 150_000)
	do := func(method string, body io.Reader) *http.Response {
		t.Helper()
		request, err := http.NewRequest(method, server.URL+recordingURL(session, recording), body)
		if err != nil {
			t.Fatal(err)
		}
		request.Header = f.uploadRequest(owner, session, recording, nil).Header
		if body != nil {
			request.ContentLength = int64(len(audio))
		}
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = response.Body.Close() })
		return response
	}
	if response := do(http.MethodPut, slowReader{bytes.NewReader(audio), 40 * time.Millisecond}); response.StatusCode != http.StatusCreated {
		t.Fatalf("slow upload = %d", response.StatusCode)
	}
	response := do(http.MethodGet, nil)
	if got, err := io.ReadAll(response.Body); err != nil || !bytes.Equal(got, audio) || response.Header.Get("Content-Length") != strconv.Itoa(len(audio)) {
		t.Fatalf("download = %d bytes, %v", len(got), err)
	}
	path := f.files()[0]
	sealed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sealed[len(sealed)-1] ^= 1
	if err := os.WriteFile(path, sealed, 0o600); err != nil {
		t.Fatal(err)
	}
	response = do(http.MethodGet, nil)
	if got, err := io.ReadAll(response.Body); err == nil {
		t.Fatalf("damaged download looked complete: %d bytes", len(got))
	}
	if err := os.WriteFile(path, sealed[:100], 0o600); err != nil {
		t.Fatal(err)
	}
	if response = do(http.MethodGet, nil); response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("unreadable file = %d", response.StatusCode)
	}
}
