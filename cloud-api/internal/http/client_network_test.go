package httpapi

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// One home or phone gets 2^64 IPv6 addresses. Counting each on its own left
// the hourly limits on puzzles and new accounts without any effect there.
func TestRegisteringCountsAnIPv6NetworkOnce(t *testing.T) {
	store := &captchaHTTPStore{}
	router := newCaptchaRouter(t, store, RouterOptions{})
	addresses := []string{"[2001:db8:1:1::1]:1", "[2001:db8:1:1:ffff::2]:1", "[2001:db8:1:2::1]:1", "203.0.113.1:1", "203.0.113.2:1"}
	for _, address := range addresses {
		puzzle := httptest.NewRequest(http.MethodGet, "/api/v1/auth/captcha", nil)
		puzzle.RemoteAddr = address
		router.ServeHTTP(httptest.NewRecorder(), puzzle)
		body := `{"username":"example_user","email":"user@example.com","password":"password1","captcha_id":"` + uuid.NewString() + `","captcha_x":137}`
		registration := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(body))
		registration.Header.Set("Content-Type", "application/json")
		registration.RemoteAddr = address
		router.ServeHTTP(httptest.NewRecorder(), registration)
	}
	for name, charges := range map[string][]captchaChargeCall{"puzzle": store.issueCharges, "registration": store.registerCharges} {
		if len(charges) != len(addresses) {
			t.Fatalf("%s: %d of %d requests were counted", name, len(charges), len(addresses))
		}
		if !bytes.Equal(charges[0].key, charges[1].key) {
			t.Errorf("%s: two addresses of one IPv6 network count separately", name)
		}
		if bytes.Equal(charges[0].key, charges[2].key) || bytes.Equal(charges[3].key, charges[4].key) {
			t.Errorf("%s: different networks count together", name)
		}
	}
}
