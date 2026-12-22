package trakt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

type paste struct {
	t    *testing.T
	out  *bytes.Buffer
	line func(authorize url.Values) string
	done bool
}

func (p *paste) Read(b []byte) (int, error) {
	if p.done {
		return 0, io.EOF
	}
	p.done = true
	for _, f := range strings.Fields(p.out.String()) {
		if u, err := url.Parse(f); err == nil && u.Path == "/oauth/authorize" {
			return copy(b, p.line(u.Query())+"\n"), nil
		}
	}
	p.t.Errorf("no authorize link printed: %q", p.out.String())
	return 0, io.EOF
}

func TestAuthorizePKCE(t *testing.T) {
	var challenge string
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		if c.path != "/oauth/token" {
			return 404, ``, nil
		}
		var b map[string]string
		json.Unmarshal(c.body, &b)
		sum := sha256.Sum256([]byte(b["code_verifier"]))
		if b["grant_type"] != "authorization_code" || b["code"] != "abc" || b["client_id"] != "cid" ||
			b["redirect_uri"] != "http://localhost" || len(b["code_verifier"]) < 43 ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			t.Errorf("token body = %s (challenge %s)", c.body, challenge)
		}
		if _, ok := b["client_secret"]; ok {
			t.Errorf("client_secret sent: %s", c.body)
		}
		return 200, tokenJSON("a1"), nil
	}}
	srv := f.start(t)
	store := &memTokens{}
	c := newClient(srv, store, now)
	c.ClientSecret, c.RedirectURI = "", "http://localhost"
	var out bytes.Buffer
	in := &paste{t: t, out: &out, line: func(q url.Values) string {
		if q.Get("response_type") != "code" || q.Get("client_id") != "cid" || q.Get("redirect_uri") != "http://localhost" ||
			q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
			t.Errorf("authorize query = %v", q)
		}
		challenge = q.Get("code_challenge")
		return "http://localhost/?code=abc&state=" + q.Get("state")
	}}
	if err := c.Authorize(context.Background(), in, &out); err != nil {
		t.Fatal(err)
	}
	if tok, _ := store.LoadToken(context.Background()); tok.Access != "a1" || tok.Refresh != "r-a1" {
		t.Errorf("token = %+v", tok)
	}
}

func TestAuthorizeBadPaste(t *testing.T) {
	for name, line := range map[string]func(url.Values) string{
		"empty":          func(url.Values) string { return "  " },
		"state mismatch": func(url.Values) string { return "http://localhost/?code=abc&state=nope" },
		"denied":         func(q url.Values) string { return "http://localhost/?error=access_denied&state=" + q.Get("state") },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{route: func(call, int) (int, string, http.Header) { return 200, tokenJSON("a1"), nil }}
			srv := f.start(t)
			store := &memTokens{}
			var out bytes.Buffer
			if err := newClient(srv, store, now).Authorize(context.Background(), &paste{t: t, out: &out, line: line}, &out); err == nil {
				t.Error("want error")
			}
			if len(f.paths()) != 0 || store.tok != nil {
				t.Errorf("calls=%v token=%v", f.paths(), store.tok)
			}
		})
	}
}

func TestAuthorizeExchangeRejected(t *testing.T) {
	f := &fake{route: func(call, int) (int, string, http.Header) { return 401, `{"error":"invalid_grant"}`, nil }}
	srv := f.start(t)
	store := &memTokens{}
	var out bytes.Buffer
	in := &paste{t: t, out: &out, line: func(url.Values) string { return "abc" }}
	if err := newClient(srv, store, now).Authorize(context.Background(), in, &out); err == nil || store.tok != nil {
		t.Errorf("err=%v token=%v", err, store.tok)
	}
}

func TestSecretlessAppUsesAuthHost(t *testing.T) {
	api := &fake{route: func(c call, n int) (int, string, http.Header) {
		if strings.HasPrefix(c.path, "/oauth/") {
			t.Errorf("oauth call on api host: %s", c.path)
		}
		return 200, `[]`, nil
	}}
	auth := &fake{route: func(c call, n int) (int, string, http.Header) {
		var b map[string]any
		json.Unmarshal(c.body, &b)
		if _, ok := b["client_secret"]; ok || b["redirect_uri"] != "http://localhost" {
			t.Errorf("body on %s: %s", c.path, c.body)
		}
		return 200, tokenJSON("a1"), nil
	}}
	apiSrv, authSrv := api.start(t), auth.start(t)
	c := newClient(apiSrv, &memTokens{}, now)
	c.AuthURL, c.ClientSecret, c.RedirectURI = authSrv.URL, "", "http://localhost"
	ctx := context.Background()
	var out bytes.Buffer
	if err := c.Authorize(ctx, &paste{t: t, out: &out, line: func(url.Values) string { return "abc" }}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), authSrv.URL+"/oauth/authorize?") {
		t.Errorf("link not on auth host: %q", out.String())
	}
	c.now = func() time.Time { return now.Add(30 * 24 * time.Hour) }
	if _, err := c.WatchedMovies(ctx); err != nil {
		t.Fatal(err)
	}
	if p := auth.paths(); !slices.Equal(p, []string{"POST /oauth/token", "POST /oauth/token"}) {
		t.Errorf("auth host calls = %v", p)
	}
	if p := api.paths(); len(p) != 1 {
		t.Errorf("api host calls = %v", p)
	}
}

func TestAuthorizeCancelWhileWaitingForPaste(t *testing.T) {
	f := &fake{route: func(call, int) (int, string, http.Header) { return 404, ``, nil }}
	srv := f.start(t)
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- newClient(srv, &memTokens{}, now).Authorize(ctx, r, io.Discard) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Ctrl-C ignored while waiting for the paste")
	}
}

func TestAuthorizeDefaultsToLocalhostRedirect(t *testing.T) {
	f := &fake{route: func(c call, n int) (int, string, http.Header) {
		var b map[string]string
		json.Unmarshal(c.body, &b)
		if b["redirect_uri"] != "http://localhost" {
			t.Errorf("token redirect_uri = %q", b["redirect_uri"])
		}
		return 200, tokenJSON("a1"), nil
	}}
	srv := f.start(t)
	var out bytes.Buffer
	in := &paste{t: t, out: &out, line: func(q url.Values) string {
		if q.Get("redirect_uri") != "http://localhost" {
			t.Errorf("authorize redirect_uri = %q", q.Get("redirect_uri"))
		}
		return "http://localhost/?code=abc&state=" + q.Get("state")
	}}
	if err := newClient(srv, &memTokens{}, now).Authorize(context.Background(), in, &out); err != nil {
		t.Fatal(err)
	}
}
