package alert

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const telegramURL = "https://api.telegram.org"

type Telegram struct {
	Token, ChatID string
	HTTP          *http.Client
	BaseURL       string
}

func (t *Telegram) Send(ctx context.Context, text string) error {
	err := t.send(ctx, text)
	if err != nil && t.Token != "" && strings.Contains(err.Error(), t.Token) {
		return errors.New(strings.ReplaceAll(err.Error(), t.Token, "REDACTED"))
	}
	return err
}

func (t *Telegram) send(ctx context.Context, text string) error {
	body, err := json.Marshal(map[string]any{"chat_id": t.ChatID, "text": text, "disable_web_page_preview": true})
	if err != nil {
		return err
	}
	endpoint := cmp.Or(t.BaseURL, telegramURL) + "/bot" + t.Token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return withoutURL(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cmp.Or(t.HTTP, http.DefaultClient).Do(req)
	if err != nil {
		return withoutURL(err)
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	json.NewDecoder(resp.Body).Decode(&r)
	if resp.StatusCode/100 != 2 || !r.OK {
		return errors.New(strings.TrimSpace(fmt.Sprintf("telegram: %d %s", resp.StatusCode, r.Description)))
	}
	return nil
}

func withoutURL(err error) error {
	if ue, ok := err.(*url.Error); ok {
		err = ue.Err
	}
	return fmt.Errorf("telegram: %w", err)
}
