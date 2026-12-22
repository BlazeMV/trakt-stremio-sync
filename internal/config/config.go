package config

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DatabaseURL       string
	StremioAuthKey    string
	TraktClientID     string
	TraktClientSecret string
	TraktRedirectURI  string
	SyncInterval      time.Duration
	DeleteLimit       int
	HealthcheckURL    string
	HeartbeatFile     string
	TelegramBotToken  string
	TelegramChatID    string
	AlertDelay        time.Duration
	AlertInterval     time.Duration
	KitsuSync         bool
	KitsuAddonURL     string
	KitsuAddLimit     int
}

func Load(getenv func(string) string, required ...string) (Config, error) {
	var missing []string
	for _, k := range required {
		if getenv(k) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing env: %s", strings.Join(missing, ", "))
	}
	c := Config{
		DatabaseURL:       getenv("DATABASE_URL"),
		StremioAuthKey:    getenv("STREMIO_AUTH_KEY"),
		TraktClientID:     getenv("TRAKT_CLIENT_ID"),
		TraktClientSecret: getenv("TRAKT_CLIENT_SECRET"),
		TraktRedirectURI:  getenv("TRAKT_REDIRECT_URI"),
		HealthcheckURL:    strings.TrimRight(strings.TrimSpace(getenv("HEALTHCHECK_URL")), "/"),
		HeartbeatFile:     cmp.Or(getenv("HEARTBEAT_FILE"), "/tmp/heartbeat"),
		TelegramBotToken:  strings.TrimSpace(getenv("TELEGRAM_BOT_TOKEN")),
		TelegramChatID:    strings.TrimSpace(getenv("TELEGRAM_CHAT_ID")),
		KitsuAddonURL:     strings.TrimRight(strings.TrimSpace(getenv("KITSU_ADDON_URL")), "/"),
	}
	if (c.TelegramBotToken == "") != (c.TelegramChatID == "") {
		return Config{}, errors.New("TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID: set both or neither")
	}
	var err error
	if c.SyncInterval, err = time.ParseDuration(cmp.Or(getenv("SYNC_INTERVAL"), "5m")); err != nil {
		return Config{}, fmt.Errorf("SYNC_INTERVAL: %w", err)
	}
	if c.SyncInterval < time.Minute {
		return Config{}, fmt.Errorf("SYNC_INTERVAL: %s is under 1m", c.SyncInterval)
	}
	if c.DeleteLimit, err = strconv.Atoi(cmp.Or(getenv("DELETE_LIMIT"), "25")); err != nil || c.DeleteLimit < 1 {
		return Config{}, fmt.Errorf("DELETE_LIMIT: want a whole number of at least 1, got %q", getenv("DELETE_LIMIT"))
	}
	if c.KitsuSync, err = strconv.ParseBool(cmp.Or(getenv("KITSU_SYNC"), "true")); err != nil {
		return Config{}, fmt.Errorf("KITSU_SYNC: want true or false, got %q", getenv("KITSU_SYNC"))
	}
	if c.KitsuAddLimit, err = strconv.Atoi(cmp.Or(getenv("KITSU_ADD_LIMIT"), "50")); err != nil || c.KitsuAddLimit < 1 {
		return Config{}, fmt.Errorf("KITSU_ADD_LIMIT: want a whole number of at least 1, got %q", getenv("KITSU_ADD_LIMIT"))
	}
	if c.AlertDelay, err = time.ParseDuration(cmp.Or(getenv("ALERT_DELAY"), "24h")); err != nil {
		return Config{}, fmt.Errorf("ALERT_DELAY: %w", err)
	}
	if c.AlertDelay < 0 {
		return Config{}, fmt.Errorf("ALERT_DELAY: %s is negative", c.AlertDelay)
	}
	if c.AlertInterval, err = time.ParseDuration(cmp.Or(getenv("ALERT_INTERVAL"), "24h")); err != nil {
		return Config{}, fmt.Errorf("ALERT_INTERVAL: %w", err)
	}
	if c.AlertInterval < time.Minute {
		return Config{}, fmt.Errorf("ALERT_INTERVAL: %s is under 1m", c.AlertInterval)
	}
	return c, nil
}
