package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type deviceTestStore struct {
	adminContractStore
	recorded     []domain.DeviceInfo
	recordedFor  uuid.UUID
	family       uuid.UUID
	signedOut    uuid.UUID
	signOutUser  uuid.UUID
	signOutErr   error
	keepHash     []byte
	keepInstall  string
	othersUser   uuid.UUID
	othersCalled int
}

func (s *deviceTestStore) RecordDevice(_ context.Context, user, family uuid.UUID, d domain.DeviceInfo, _ time.Time) error {
	s.recorded = append(s.recorded, d)
	s.recordedFor, s.family = user, family
	return nil
}

func (s *deviceTestStore) SignOutDevice(_ context.Context, user, device uuid.UUID, _ time.Time) error {
	s.signOutUser, s.signedOut = user, device
	return s.signOutErr
}

func (s *deviceTestStore) SignOutOtherDevices(_ context.Context, user uuid.UUID, keepHash []byte, keepInstall string, _ time.Time) error {
	s.othersCalled++
	s.othersUser, s.keepHash, s.keepInstall = user, keepHash, keepInstall
	return nil
}

func newDeviceRouter(t *testing.T, store *deviceTestStore) (http.Handler, auth.TokenIssuer, time.Time) {
	t.Helper()
	_, issuer, now := newAdminContractRouter(t, &store.adminContractStore)
	return NewRouter(RouterOptions{Config: configForTest(), Store: store, Tokens: issuer, Now: func() time.Time { return now }}), issuer, now
}

func deviceRequest(router http.Handler, method, path, token, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

func TestParseDeviceInfoKeepsOnlyValidDetails(t *testing.T) {
	info, ok := domain.ParseDeviceInfo(" abc-123 ", "iOS", " iPhone 16 Pro ", "1.4.0", "Simulator")
	if !ok || info != (domain.DeviceInfo{InstallID: "abc-123", Platform: "ios", Model: "iPhone 16 Pro", AppVersion: "1.4.0", Virtual: "simulator"}) {
		t.Fatalf("info = %+v ok=%v", info, ok)
	}
	info, ok = domain.ParseDeviceInfo("abc", "toaster", strings.Repeat("x", 65), "1.0\x07beta", "")
	if !ok || info != (domain.DeviceInfo{InstallID: "abc"}) {
		t.Fatalf("invalid details were kept: %+v", info)
	}
	if info, _ = domain.ParseDeviceInfo("abc", "windows", "PC", "1", "Xen"); info.Virtual != "other" {
		t.Fatalf("invalid details were kept: %+v", info)
	}
	for _, install := range []string{"", "   ", strings.Repeat("a", 129), "a\x00b"} {
		if _, ok := domain.ParseDeviceInfo(install, "ios", "iPhone", "1", ""); ok {
			t.Fatalf("install %q accepted", install)
		}
	}
}

func TestLoginRecordsReportedDeviceAndStaysOptional(t *testing.T) {
	hash, err := auth.HashPassword("Aa123456")
	if err != nil {
		t.Fatal(err)
	}
	user := domain.User{ID: uuid.New(), Username: "alice_01", Role: string(domain.RoleUser)}
	store := &deviceTestStore{adminContractStore: adminContractStore{enabled: true, phoneUser: user, phoneHash: hash}}
	router, _, _ := newDeviceRouter(t, store)
	body := `{"identifier":"alice_01","password":"Aa123456"}`

	response := deviceRequest(router, http.MethodPost, "/api/v1/auth/login", "", body, nil)
	if response.Code != http.StatusOK || len(store.recorded) != 0 {
		t.Fatalf("login without headers: status %d, recorded %d", response.Code, len(store.recorded))
	}
	response = deviceRequest(router, http.MethodPost, "/api/v1/auth/login", "", body, map[string]string{
		domain.HeaderInstallID: "install-1", domain.HeaderPlatform: "ios", domain.HeaderDeviceModel: "iPhone 16 Pro", domain.HeaderAppVersion: "1.4.0",
		domain.HeaderVirtual: "simulator",
	})
	if response.Code != http.StatusOK || len(store.recorded) != 1 {
		t.Fatalf("login with headers: status %d, recorded %d", response.Code, len(store.recorded))
	}
	last := store.refreshes[len(store.refreshes)-1]
	if store.recordedFor != user.ID || store.family != last.FamilyID || store.recorded[0].Model != "iPhone 16 Pro" || store.recorded[0].Virtual != "simulator" {
		t.Fatalf("recorded %+v for %s family %s", store.recorded[0], store.recordedFor, store.family)
	}
}

func TestSignOutDeviceUsesTokenSubject(t *testing.T) {
	owner := uuid.New()
	store := &deviceTestStore{adminContractStore: adminContractStore{enabled: true}}
	router, issuer, now := newDeviceRouter(t, store)
	token := adminAccessToken(t, issuer, owner, domain.RoleUser, now)
	device := uuid.New()

	response := deviceRequest(router, http.MethodDelete, "/api/v1/users/me/devices/"+device.String(), token, "", nil)
	if response.Code != http.StatusNoContent || store.signOutUser != owner || store.signedOut != device {
		t.Fatalf("status %d user %s device %s", response.Code, store.signOutUser, store.signedOut)
	}
	store.signOutErr = domain.ErrNotFound
	if response = deviceRequest(router, http.MethodDelete, "/api/v1/users/me/devices/"+uuid.NewString(), token, "", nil); response.Code != http.StatusNotFound {
		t.Fatalf("missing device status %d", response.Code)
	}
	if response = deviceRequest(router, http.MethodDelete, "/api/v1/users/me/devices/not-a-uuid", token, "", nil); response.Code != http.StatusBadRequest {
		t.Fatalf("bad id status %d", response.Code)
	}
	if response = deviceRequest(router, http.MethodDelete, "/api/v1/users/me/devices/"+device.String(), "", "", nil); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status %d", response.Code)
	}
}

func TestSignOutOtherDevicesNeedsOwnTokenAndInstall(t *testing.T) {
	owner := uuid.New()
	store := &deviceTestStore{adminContractStore: adminContractStore{enabled: true}}
	router, issuer, now := newDeviceRouter(t, store)
	token := adminAccessToken(t, issuer, owner, domain.RoleUser, now)
	refresh := strings.Repeat("A", 43)
	body := `{"refresh_token":"` + refresh + `"}`

	if response := deviceRequest(router, http.MethodPost, "/api/v1/users/me/devices/sign-out-others", token, body, nil); response.Code != http.StatusBadRequest || store.othersCalled != 0 {
		t.Fatalf("without install header: status %d calls %d", response.Code, store.othersCalled)
	}
	headers := map[string]string{domain.HeaderInstallID: "install-1"}
	if response := deviceRequest(router, http.MethodPost, "/api/v1/users/me/devices/sign-out-others", token, `{"refresh_token":"short"}`, headers); response.Code != http.StatusBadRequest {
		t.Fatalf("bad token status %d", response.Code)
	}
	response := deviceRequest(router, http.MethodPost, "/api/v1/users/me/devices/sign-out-others", token, body, headers)
	if response.Code != http.StatusNoContent || store.othersUser != owner || store.keepInstall != "install-1" || !auth.SecretHashEqual(store.keepHash, auth.HashSecret(refresh)) {
		t.Fatalf("status %d user %s install %q", response.Code, store.othersUser, store.keepInstall)
	}
}
