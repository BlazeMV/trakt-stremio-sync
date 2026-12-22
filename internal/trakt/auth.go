package trakt

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultRedirect = "http://localhost"

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	CreatedAt    int64  `json:"created_at"`
}

func (t tokenResponse) token() Token {
	return Token{
		Access:    t.AccessToken,
		Refresh:   t.RefreshToken,
		ExpiresAt: time.Unix(t.CreatedAt+t.ExpiresIn, 0).UTC(),
	}
}

func (c *Client) Authorize(ctx context.Context, in io.Reader, out io.Writer) error {
	verifier, err := randomString(32)
	if err != nil {
		return err
	}
	state, err := randomString(16)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.ClientID},
		"redirect_uri":          {c.redirectURI()},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	fmt.Fprintf(out, "Open this link and approve:\n\n  %s/oauth/authorize?%s\n\nAfter approving, the browser lands on a page that fails to load. Paste that page's full URL here: ", c.authBase(), q.Encode())
	type read struct {
		line string
		err  error
	}
	ch := make(chan read, 1)
	go func() {
		line, err := bufio.NewReader(in).ReadString('\n')
		ch <- read{line, err}
	}()
	var r read
	select {
	case <-ctx.Done():
		fmt.Fprintln(out)
		return ctx.Err()
	case r = <-ch:
	}
	if r.err != nil && !errors.Is(r.err, io.EOF) {
		return r.err
	}
	code, err := pastedCode(strings.TrimSpace(r.line), state)
	if err != nil {
		return err
	}
	status, body, _, err := c.send(ctx, http.MethodPost, "/oauth/token", c.withSecret(map[string]string{
		"code":          code,
		"client_id":     c.ClientID,
		"redirect_uri":  c.redirectURI(),
		"grant_type":    "authorization_code",
		"code_verifier": verifier,
	}), "")
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("trakt token exchange: status %d: %.200s", status, body)
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return fmt.Errorf("trakt token exchange: %w", err)
	}
	return c.Tokens.SaveToken(ctx, tr.token())
}

func pastedCode(s, state string) (string, error) {
	if s == "" {
		return "", errors.New("trakt auth: nothing pasted")
	}
	if !strings.Contains(s, "?") {
		return s, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("trakt auth: %w", err)
	}
	q := u.Query()
	switch {
	case q.Get("error") != "":
		return "", fmt.Errorf("trakt auth: %s", q.Get("error"))
	case q.Get("state") != state:
		return "", errors.New("trakt auth: state does not match this login, run `worker auth` again")
	case q.Get("code") == "":
		return "", errors.New("trakt auth: no code in the pasted URL")
	}
	return q.Get("code"), nil
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (c *Client) redirectURI() string { return cmp.Or(c.RedirectURI, defaultRedirect) }

func (c *Client) withSecret(req map[string]string) map[string]string {
	if c.ClientSecret != "" {
		req["client_secret"] = c.ClientSecret
	}
	return req
}

func (c *Client) refresh(ctx context.Context, tok Token) (Token, error) {
	status, body, _, err := c.send(ctx, http.MethodPost, "/oauth/token", c.withSecret(map[string]string{
		"refresh_token": tok.Refresh,
		"client_id":     c.ClientID,
		"redirect_uri":  c.redirectURI(),
		"grant_type":    "refresh_token",
	}), "")
	if err != nil {
		return Token{}, err
	}
	if status != http.StatusOK {
		return Token{}, fmt.Errorf("trakt refresh rejected (status %d), run `worker auth` again", status)
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return Token{}, fmt.Errorf("trakt refresh: %w", err)
	}
	next := tr.token()
	if err := c.Tokens.SaveToken(ctx, next); err != nil {
		return Token{}, err
	}
	return next, nil
}
