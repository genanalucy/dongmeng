package mail

import (
	"bufio"
	"context"
	"encoding/base64"
	"net"
	"strings"
	"testing"
	"time"
)

// mailServer answers like the Postfix on the server. refuse is the start of a
// command it turns down; silent makes it stop answering at DATA.
func mailServer(t *testing.T, refuse string, silent bool) (int, <-chan string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	said := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var all strings.Builder
		defer func() { said <- all.String() }()
		answer := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
		answer("220 localhost ESMTP")
		inMessage := false
		for lines := bufio.NewScanner(conn); lines.Scan(); {
			line := lines.Text()
			all.WriteString(line + "\n")
			switch {
			case inMessage:
				if line == "." {
					inMessage = false
					answer("250 queued")
				}
			case refuse != "" && strings.HasPrefix(line, refuse):
				answer("550 no")
			case line == "DATA" && silent:
			case line == "DATA":
				inMessage = true
				answer("354 go ahead")
			case line == "QUIT":
				answer("221 bye")
				return
			default:
				answer("250 ok")
			}
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, said
}

func networkSender(t *testing.T, port int) *SMTPRegistrationCodeSender {
	t.Helper()
	sender, err := NewSMTPRegistrationCodeSender(SMTPConfig{Host: "127.0.0.1", Port: port, From: "no-reply@example.com", ConnectTimeout: time.Second, SendTimeout: time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return sender
}

func TestASignInCodeReachesTheMailServer(t *testing.T) {
	port, said := mailServer(t, "", false)
	if err := networkSender(t, port).SendSignInCode(context.Background(), "ada@example.com", "123456"); err != nil {
		t.Fatal(err)
	}
	got := <-said
	for _, want := range []string{"MAIL FROM:<no-reply@example.com>", "RCPT TO:<ada@example.com>", "To: ada@example.com\n", "\n.\nQUIT\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in\n%s", want, got)
		}
	}
	_, body, _ := strings.Cut(got, "\n\n")
	body, _, _ = strings.Cut(body, "\n.\n")
	text, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\n", ""))
	if err != nil || !strings.Contains(string(text), "123456") {
		t.Errorf("body = %q, %v", text, err)
	}
}

// Whatever goes wrong, the person must hear that no code is on its way.
func TestAMailThatWasNotTakenIsAnError(t *testing.T) {
	for name, test := range map[string]struct {
		refuse string
		silent bool
	}{"sender refused": {refuse: "MAIL"}, "address refused": {refuse: "RCPT"}, "message refused": {refuse: "DATA"}, "no answer": {silent: true}} {
		t.Run(name, func(t *testing.T) {
			port, _ := mailServer(t, test.refuse, test.silent)
			began := time.Now()
			if err := networkSender(t, port).SendSignInCode(context.Background(), "ada@example.com", "123456"); err == nil {
				t.Error("no error")
			}
			if took := time.Since(began); took > 3*time.Second {
				t.Errorf("took %v, the limit is one second", took)
			}
		})
	}
	t.Run("nobody there", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		if err := networkSender(t, port).SendSignInCode(context.Background(), "ada@example.com", "123456"); err == nil {
			t.Error("no error")
		}
	})
}
