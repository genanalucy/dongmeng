package ast

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Nothing has been said to the provider while the connection is being opened,
// so one network hiccup need not cost the sentence. An answer is final.
func TestQwenDialsAgainAfterANetworkHiccup(t *testing.T) {
	ready := func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var update map[string]any
		_ = wsjson.Read(r.Context(), conn, &update)
		_ = wsjson.Write(r.Context(), conn, configuredSession())
		_, _, _ = conn.Read(r.Context())
	}
	for name, test := range map[string]struct {
		broken int // how many dials the network loses
		status int // what the provider answers after that, 0 for a session
		dials  int
		want   string
	}{
		"one lost":            {broken: 1, dials: 2},
		"still down":          {broken: 9, dials: 2, want: "QWEN_CONNECT_FAILED"},
		"lost, then too many": {broken: 1, status: http.StatusTooManyRequests, dials: 2, want: QwenRateLimited},
		"wrong key":           {status: http.StatusUnauthorized, dials: 1, want: "QWEN_CONNECT_FAILED"},
		"too many":            {status: http.StatusTooManyRequests, dials: 1, want: QwenRateLimited},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.status != 0 {
					http.Error(w, "private detail", test.status)
					return
				}
				ready(w, r)
			}))
			defer server.Close()
			dials := 0
			client := server.Client()
			transport := client.Transport.(*http.Transport).Clone()
			transport.DisableKeepAlives = true
			transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				dials++
				if dials <= test.broken {
					return nil, errors.New("connection reset by peer")
				}
				return new(net.Dialer).DialContext(ctx, network, address)
			}
			client.Transport = transport
			session, err := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: client}.
				Start(ctx, StartRequest{TargetLanguage: "en"}, discardSink{})
			got := ""
			if err != nil {
				got = err.Error()
			} else {
				_ = session.Close()
			}
			if got != test.want || dials != test.dials {
				t.Errorf("error %q after %d dials, want %q after %d", got, dials, test.want, test.dials)
			}
		})
	}
}

// A dial that already took long is not repeated: the app waits for the answer.
func TestQwenDoesNotDialAgainAfterASlowFailure(t *testing.T) {
	limit := qwenRedialWithin
	qwenRedialWithin = 20 * time.Millisecond
	defer func() { qwenRedialWithin = limit }()
	dials := 0
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		dials++
		time.Sleep(60 * time.Millisecond)
		return nil, errors.New("connection reset by peer")
	}}
	_, err := qwenClient{apiKey: "test", host: "provider.invalid", httpClient: &http.Client{Transport: transport}}.
		Start(context.Background(), StartRequest{TargetLanguage: "en"}, discardSink{})
	if err == nil || err.Error() != "QWEN_CONNECT_FAILED" || dials != 1 {
		t.Fatalf("error %v after %d dials", err, dials)
	}
}
