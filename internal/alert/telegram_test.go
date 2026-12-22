package alert

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestTelegramSend(t *testing.T) {
	var method, path, ctype string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, ctype = r.Method, r.URL.Path, r.Header.Get("Content-Type")
		json.NewDecoder(r.Body).Decode(&body)
		io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	defer srv.Close()

	tg := &Telegram{Token: "123:SECRET", ChatID: "42", BaseURL: srv.URL}
	if err := tg.Send(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/bot123:SECRET/sendMessage" || ctype != "application/json" {
		t.Errorf("request: %s %s %s", method, path, ctype)
	}
	want := map[string]any{"chat_id": "42", "text": "hi", "disable_web_page_preview": true}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body %v, want %v", body, want)
	}
}

func TestTelegramErrorHidesToken(t *testing.T) {
	const tok = "123:SECRET"
	for _, c := range []struct {
		name, token  string
		status       int
		body         string
		want, forbid []string
	}{
		{"bad request", tok, 400, `{"ok":false,"description":"Bad Request: chat not found"}`, []string{"400", "chat not found"}, []string{"SECRET"}},
		{"rate limited", tok, 429, "Too Many Requests", []string{"429"}, []string{"SECRET"}},
		{"ok false", tok, 200, `{"ok":false,"description":"Forbidden: bot was blocked by the user"}`, []string{"200", "blocked"}, []string{"SECRET"}},
		{"echoed token", tok, 404, `{"ok":false,"description":"Not Found: /bot123:SECRET/sendMessage"}`, []string{"404", "REDACTED"}, []string{"SECRET"}},
		{"connection refused", tok, 0, "", nil, []string{"SECRET", "/bot"}},
		{"bad token", tok + "\n", 200, `{"ok":true}`, []string{"telegram:"}, []string{"SECRET", "/bot"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				io.WriteString(w, c.body)
			}))
			if c.status == 0 {
				srv.Close()
			} else {
				defer srv.Close()
			}
			err := (&Telegram{Token: c.token, ChatID: "42", BaseURL: srv.URL}).Send(context.Background(), "hi")
			if err == nil {
				t.Fatal("want error")
			}
			for _, s := range c.want {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q lacks %q", err, s)
				}
			}
			for _, s := range c.forbid {
				if strings.Contains(err.Error(), s) {
					t.Errorf("error %q has %q", err, s)
				}
			}
		})
	}
}
