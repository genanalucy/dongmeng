package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestClientInfoTakesOnlyTheAppAndItsSystem(t *testing.T) {
	for agent, want := range map[string][3]string{
		"LiveTrans/1 CFNetwork/3860.100.1 Darwin/25.1.0":                     {"ios", "1", "Darwin 25.1"},
		"LiveTrans/0.1.0+ba9a8ec (iOS 26.1)":                                 {"ios", "0.1.0+ba9a8ec", "iOS 26.1"},
		"LiveTrans/1.4 (Android 15)":                                         {"android", "1.4", "Android 15"},
		"okhttp/4.12.0":                                                      {"android", "", ""},
		"Dalvik/2.1.0 (Linux; U; Android 14; Somebody's phone Build/UP1A.1)": {"android", "", "Android 14"},
		"Mozilla/5.0 (Linux; Android 14; K) AppleWebKit/537.36":              {"web", "", "Android 14"},
		"curl/8.5.0":                        {"other", "", ""},
		"LiveTrans/somebody@example.com":    {"other", "", ""},
		"LiveTrans/1\nlevel=ERROR (iOS 26)": {"other", "", "iOS 26"},
		"":                                  {},
	} {
		kind, version, system := clientInfo(agent)
		if got := [3]string{kind, version, system}; got != want {
			t.Errorf("%q: got %q, want %q", agent, got, want)
		}
	}
}

func TestTheLogSaysWhichAppStartedATranslation(t *testing.T) {
	var log syncBuffer
	ts := httptest.NewServer(New(Options{ASTClient: meteredProvider{}, Logger: slog.New(slog.NewTextHandler(&log, nil))}).Handler())
	defer ts.Close()
	conn, _, err := websocket.Dial(context.Background(), ts.URL+"/ws/translate", &websocket.DialOptions{HTTPHeader: http.Header{
		"Origin": {"http://localhost:5173"}, "User-Agent": {"LiveTrans/1 CFNetwork/3860.100.1 Darwin/25.1.0"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	start(t, conn, nil)
	if event := readEvent(t, conn); event.Type != "ready" {
		t.Fatalf("event = %#v", event)
	}
	if want := `event=seat_taken active=1 limit=0 client=ios app_version=1 os="Darwin 25.1"`; !strings.Contains(log.String(), want) {
		t.Errorf("not in the log: %s\n%s", want, log.String())
	}
}
