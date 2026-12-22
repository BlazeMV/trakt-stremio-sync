package stremio

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const (
	DefaultBaseURL = "https://api.strem.io/api"
	collection     = "libraryItem"
	putBatch       = 50
)

type Client struct {
	BaseURL string
	AuthKey string
	HTTP    *http.Client
}

func (c *Client) Meta(ctx context.Context) (map[string]time.Time, error) {
	var rows [][2]json.RawMessage
	if err := c.call(ctx, "datastoreMeta", map[string]any{"collection": collection}, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		var id string
		if err := json.Unmarshal(r[0], &id); err != nil {
			return nil, fmt.Errorf("datastoreMeta id %s: %w", r[0], err)
		}
		t, err := metaTime(r[1])
		if err != nil {
			return nil, fmt.Errorf("datastoreMeta %s: %w", id, err)
		}
		out[id] = t
	}
	return out, nil
}

func metaTime(raw json.RawMessage) (time.Time, error) {
	var ms int64
	if err := json.Unmarshal(raw, &ms); err == nil {
		return time.UnixMilli(ms).UTC(), nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return time.Time{}, fmt.Errorf("mtime %s: want epoch ms", raw)
	}
	return parseTime(s)
}

func (c *Client) Get(ctx context.Context, ids []string) ([]Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var items []Item
	err := c.call(ctx, "datastoreGet", map[string]any{"collection": collection, "ids": ids, "all": false}, &items)
	return items, err
}

func (c *Client) Put(ctx context.Context, items []Item) error {
	for start := 0; start < len(items); start += putBatch {
		batch := items[start:min(start+putBatch, len(items))]
		if err := c.call(ctx, "datastorePut", map[string]any{"collection": collection, "changes": batch}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) UserID(ctx context.Context) (string, error) {
	var u struct {
		ID string `json:"_id"`
	}
	if err := c.call(ctx, "getUser", map[string]any{"type": "GetUser"}, &u); err != nil {
		return "", err
	}
	if u.ID == "" {
		return "", errors.New("stremio getUser: no user id")
	}
	return u.ID, nil
}

type apiError struct {
	Message string `json:"message"`
	Code    int    `json:"code"`
}

func (c *Client) call(ctx context.Context, method string, args map[string]any, result any) error {
	body := map[string]any{"authKey": c.AuthKey}
	for k, v := range args {
		body[k] = v
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cmp.Or(c.BaseURL, DefaultBaseURL)+"/"+method, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("stremio %s: %w", method, err)
	}
	defer resp.Body.Close()
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *apiError       `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return fmt.Errorf("stremio %s: status %d: %w", method, resp.StatusCode, err)
	}
	if env.Error != nil {
		return fmt.Errorf("stremio %s: %s (code %d)", method, env.Error.Message, env.Error.Code)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("stremio %s: status %d", method, resp.StatusCode)
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, result); err != nil {
		return fmt.Errorf("stremio %s: %w", method, err)
	}
	return nil
}
