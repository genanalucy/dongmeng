package httpapi

import (
	"bufio"
	"context"
	"crypto/hmac"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/recordings"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	recordingStartedAtHeader  = "X-LiveTrans-Recording-Started-At"
	recordingDurationMSHeader = "X-LiveTrans-Recording-Duration-Ms"
	maxRecordingDurationMS    = int64(7 * 24 * time.Hour / time.Millisecond)
	// recordingIdleTimeout ends a transfer that makes no progress.
	recordingIdleTimeout = time.Minute
	// recordingFinishTimeout bounds database work after the audio arrived,
	// which must complete even when the client has already gone.
	recordingFinishTimeout = 15 * time.Second
)

// RecordingOptions enables cloud copies of recordings.
type RecordingOptions struct {
	Blobs   recordings.Blobs
	Cleaner *recordings.Cleaner
}

// errRecordingBody marks an upload whose body broke off or did not match its
// declared length, as opposed to a failure on our side.
var errRecordingBody = errors.New("recording body is incomplete")

type recordingResponse struct {
	RecordingID uuid.UUID `json:"recording_id"`
	SessionID   uuid.UUID `json:"session_id"`
	SizeBytes   int64     `json:"size_bytes"`
	DurationMS  int64     `json:"duration_ms"`
	ContentType string    `json:"content_type"`
	StartedAt   time.Time `json:"started_at"`
	CreatedAt   time.Time `json:"created_at"`
}

func publicRecording(value domain.Recording) recordingResponse {
	return recordingResponse{RecordingID: value.RecordingID, SessionID: value.SessionID, SizeBytes: value.SizeBytes, DurationMS: value.DurationMS, ContentType: value.ContentType, StartedAt: value.StartedAt.UTC(), CreatedAt: value.CreatedAt.UTC()}
}

// transfer replaces the server's fixed read and write timeouts, which are far
// too short for audio, with an idle timeout inside an overall limit.
type transfer struct {
	controller *http.ResponseController
	end        time.Time
}

func newTransfer(w http.ResponseWriter) transfer {
	return transfer{controller: http.NewResponseController(w), end: time.Now().Add(recordings.MaxTransferTime)}
}

func (t transfer) extend() {
	deadline := time.Now().Add(recordingIdleTimeout)
	if deadline.After(t.end) {
		deadline = t.end
	}
	// Writers without deadlines (tests) report ErrNotSupported.
	_ = t.controller.SetReadDeadline(deadline)
	_ = t.controller.SetWriteDeadline(deadline)
}

type transferReader struct {
	transfer
	body io.Reader
}

func (r transferReader) Read(out []byte) (int, error) {
	r.extend()
	count, err := r.body.Read(out)
	if err != nil && err != io.EOF {
		err = errRecordingBody
	}
	return count, err
}

type transferWriter struct {
	transfer
	response io.Writer
}

func (w transferWriter) Write(data []byte) (int, error) {
	w.extend()
	return w.response.Write(data)
}

func recordingPath(r *http.Request) (session, recording uuid.UUID, ok bool) {
	session, sessionOK := strictUUID(chi.URLParam(r, "sessionID"))
	recording, recordingOK := strictUUID(chi.URLParam(r, "recordingID"))
	return session, recording, sessionOK && recordingOK
}

func recordingError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, domain.ErrRecordingLimitExceeded) {
		writeError(w, r, http.StatusConflict, "recording_limit_exceeded")
		return
	}
	domainError(w, r, err)
}

// warnRecording logs only the failing stage, never identifiers or content.
func (a api) warnRecording(r *http.Request, stage string) {
	if a.logger != nil {
		a.logger.Warn("recording request failed", "request_id", RequestIDFromContext(r.Context()), "stage", stage)
	}
}

func (a api) recordingUpload(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	sessionID, recordingID, ok := recordingPath(r)
	if !ok {
		inputError(w, r)
		return
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != domain.RecordingContentType {
		writeError(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type")
		return
	}
	startedAt, startedErr := time.Parse(time.RFC3339, r.Header.Get(recordingStartedAtHeader))
	duration, durationErr := strconv.ParseInt(r.Header.Get(recordingDurationMSHeader), 10, 64)
	if startedErr != nil || startedAt.IsZero() || durationErr != nil || duration < 1 || duration > maxRecordingDurationMS {
		inputError(w, r)
		return
	}
	// The declared length is reserved from the user's quota before any audio is
	// accepted, so parallel uploads cannot exceed it together.
	size := r.ContentLength
	switch {
	case size < 0:
		writeError(w, r, http.StatusLengthRequired, "length_required")
		return
	case size == 0:
		inputError(w, r)
		return
	case size > a.recordingMaxBytes:
		writeError(w, r, http.StatusRequestEntityTooLarge, "recording_too_large")
		return
	}
	mac, err := a.historyCipher.RecordingMAC(p.id)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "internal_error")
		return
	}
	recording, begun, err := a.store.BeginRecording(r.Context(), domain.Recording{
		ID: uuid.New(), UserID: p.id, SessionID: sessionID, RecordingID: recordingID,
		KeyVersion: a.historyCipher.KeyVersion(), SizeBytes: size, DurationMS: duration,
		ContentType: domain.RecordingContentType, StartedAt: startedAt.UTC().Truncate(time.Microsecond), CreatedAt: a.now().UTC(),
	}, a.recordingUserMaxBytes)
	if err != nil {
		recordingError(w, r, err)
		return
	}
	if !begun && recording.SizeBytes != size {
		writeError(w, r, http.StatusConflict, "conflict")
		return
	}

	// The body is read through a hard limit and must match the declared length.
	link := newTransfer(w)
	body := bufio.NewReaderSize(transferReader{link, http.MaxBytesReader(w, r.Body, size)}, 32<<10)
	receive := func(out io.Writer) error {
		written, err := io.Copy(out, body)
		if err == nil && written != size {
			return errRecordingBody
		}
		return err
	}
	if !begun {
		// Same client id already stored: succeed only for the same audio.
		if receive(mac) != nil {
			inputError(w, r)
			return
		}
		link.extend()
		a.repeatedRecording(w, r, recording, mac.Sum(nil))
		return
	}

	// The reservation must be settled even if the client disconnects.
	finish := context.WithoutCancel(r.Context())
	release := func() {
		ctx, cancel := context.WithTimeout(finish, recordingFinishTimeout)
		defer cancel()
		// If either step fails the row remains and the cleaner takes over.
		if a.recordings.Blobs.Remove(recording.ID) != nil || a.store.RecordingFileRemoved(ctx, recording.ID, a.now().UTC()) != nil {
			a.warnRecording(r, "release")
		}
	}

	// An MP4 file starts with an ftyp box; the declared type alone is not proof.
	header, err := body.Peek(8)
	if err != nil && err != io.EOF {
		release()
		inputError(w, r)
		return
	}
	if err != nil || string(header[4:]) != "ftyp" {
		release()
		writeError(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type")
		return
	}
	err = a.recordings.Blobs.Write(recording.ID, func(file io.Writer) error {
		sealed, err := a.historyCipher.SealRecording(file, p.id, recording.ID)
		if err != nil {
			return err
		}
		if err := receive(io.MultiWriter(mac, sealed)); err != nil {
			return err
		}
		return sealed.Close()
	})
	link.extend()
	if errors.Is(err, errRecordingBody) {
		release()
		inputError(w, r)
		return
	}
	if err != nil {
		release()
		a.warnRecording(r, "write")
		writeError(w, r, http.StatusInternalServerError, "internal_error")
		return
	}
	digest := mac.Sum(nil)
	ctx, cancelComplete := context.WithTimeout(finish, recordingFinishTimeout)
	defer cancelComplete()
	stored, created, err := a.store.CompleteRecording(ctx, p.id, recording.ID, digest, a.now().UTC())
	switch {
	case errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrUnauthorized):
		release()
		recordingError(w, r, err)
	case err != nil:
		// The commit may have happened. Leave the file to its row: either it is
		// stored, or the cleaner removes it as abandoned.
		a.warnRecording(r, "complete")
		writeError(w, r, http.StatusInternalServerError, "internal_error")
	case created:
		writeJSON(w, http.StatusCreated, publicRecording(stored))
	default:
		release()
		a.repeatedRecording(w, r, stored, digest)
	}
}

func (a api) repeatedRecording(w http.ResponseWriter, r *http.Request, stored domain.Recording, digest []byte) {
	if !hmac.Equal(stored.ContentMAC, digest) {
		writeError(w, r, http.StatusConflict, "conflict")
		return
	}
	writeJSON(w, http.StatusOK, publicRecording(stored))
}

func (a api) recordingList(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	sessionID, ok := strictUUID(chi.URLParam(r, "sessionID"))
	if !ok {
		inputError(w, r)
		return
	}
	values, err := a.store.ListRecordings(r.Context(), p.id, sessionID)
	if err != nil {
		recordingError(w, r, err)
		return
	}
	out := make([]recordingResponse, 0, len(values))
	for _, value := range values {
		out = append(out, publicRecording(value))
	}
	writeJSON(w, http.StatusOK, map[string]any{"recordings": out})
}

func (a api) recordingDownload(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	sessionID, recordingID, ok := recordingPath(r)
	if !ok {
		inputError(w, r)
		return
	}
	recording, err := a.store.RecordingByClientID(r.Context(), p.id, sessionID, recordingID)
	if err != nil {
		recordingError(w, r, err)
		return
	}
	file, err := a.recordings.Blobs.Open(recording.ID)
	if errors.Is(err, fs.ErrNotExist) {
		// A delete between the lookup and the open lets the cleaner take the
		// file first. That is a deleted recording, not a storage failure.
		if _, lookupErr := a.store.RecordingByClientID(r.Context(), p.id, sessionID, recordingID); errors.Is(lookupErr, domain.ErrNotFound) {
			recordingError(w, r, lookupErr)
			return
		}
	}
	if err != nil {
		a.warnRecording(r, "open")
		writeError(w, r, http.StatusInternalServerError, "internal_error")
		return
	}
	defer func() { _ = file.Close() }()
	var audio *bufio.Reader
	plain, err := a.historyCipher.OpenRecording(file, p.id, recording.ID, recording.KeyVersion)
	if err == nil {
		audio = bufio.NewReaderSize(plain, 32<<10)
		_, err = audio.Peek(1)
	}
	if err != nil {
		a.warnRecording(r, "decrypt")
		writeError(w, r, http.StatusInternalServerError, "internal_error")
		return
	}
	w.Header().Set("Content-Type", recording.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(recording.SizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	// Damage found later cannot change the status. Sending less than the
	// declared length makes the server drop the connection, so the client sees
	// a failed download rather than a complete file.
	if _, err := io.Copy(transferWriter{newTransfer(w), w}, audio); err != nil {
		a.warnRecording(r, "download")
	}
}

func (a api) recordingDelete(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	sessionID, recordingID, ok := recordingPath(r)
	if !ok {
		inputError(w, r)
		return
	}
	if err := a.store.DeleteRecording(r.Context(), p.id, sessionID, recordingID, a.now().UTC()); err != nil {
		recordingError(w, r, err)
		return
	}
	a.recordings.Cleaner.Wake()
	w.WriteHeader(http.StatusNoContent)
}

// wakeRecordingCleaner removes files soon after a session or account deletion.
func (a api) wakeRecordingCleaner() {
	if a.recordings != nil {
		a.recordings.Cleaner.Wake()
	}
}
