package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestConfigRequiresVars(t *testing.T) {
	_, err := Load(env(nil), "DATABASE_URL", "STREMIO_AUTH_KEY")
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || !strings.Contains(err.Error(), "STREMIO_AUTH_KEY") {
		t.Fatalf("err = %v", err)
	}
	cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x"}), "DATABASE_URL")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SyncInterval != 5*time.Minute || cfg.DeleteLimit != 25 || cfg.HeartbeatFile != "/tmp/heartbeat" || cfg.DatabaseURL != "postgres://x" {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestConfigRejectsBadValues(t *testing.T) {
	for name, m := range map[string]map[string]string{
		"interval":      {"SYNC_INTERVAL": "soon"},
		"short":         {"SYNC_INTERVAL": "10s"},
		"limit":         {"DELETE_LIMIT": "many"},
		"limitNegative": {"DELETE_LIMIT": "-1"},
	} {
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%s: accepted %v", name, m)
		}
	}
	cfg, err := Load(env(map[string]string{"SYNC_INTERVAL": "15m", "DELETE_LIMIT": "40", "HEALTHCHECK_URL": "https://hc-ping.com/x"}))
	if err != nil || cfg.SyncInterval != 15*time.Minute || cfg.DeleteLimit != 40 || cfg.HealthcheckURL != "https://hc-ping.com/x" {
		t.Errorf("cfg = %+v, err = %v", cfg, err)
	}
	cfg, err = Load(env(map[string]string{"HEALTHCHECK_URL": " https://hc-ping.com/x/\n"}))
	if err != nil || cfg.HealthcheckURL != "https://hc-ping.com/x" {
		t.Errorf("HealthcheckURL = %q, err = %v", cfg.HealthcheckURL, err)
	}
}

func TestConfigAlerts(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil || cfg.AlertDelay != 24*time.Hour || cfg.AlertInterval != 24*time.Hour || cfg.TelegramBotToken != "" || cfg.TelegramChatID != "" {
		t.Errorf("defaults = %+v, err = %v", cfg, err)
	}
	cfg, err = Load(env(map[string]string{"ALERT_DELAY": "0s", "ALERT_INTERVAL": "90m"}))
	if err != nil || cfg.AlertDelay != 0 || cfg.AlertInterval != 90*time.Minute {
		t.Errorf("cfg = %+v, err = %v", cfg, err)
	}
	for name, m := range map[string]map[string]string{
		"delayBad":      {"ALERT_DELAY": "later"},
		"delayNegative": {"ALERT_DELAY": "-1m"},
		"intervalBad":   {"ALERT_INTERVAL": "daily"},
		"intervalShort": {"ALERT_INTERVAL": "30s"},
	} {
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%s: accepted %v", name, m)
		}
	}
}

func TestConfigTelegramPair(t *testing.T) {
	for name, m := range map[string]map[string]string{
		"tokenOnly": {"TELEGRAM_BOT_TOKEN": "123:abc"},
		"chatOnly":  {"TELEGRAM_CHAT_ID": "42"},
		"blankChat": {"TELEGRAM_BOT_TOKEN": "123:abc", "TELEGRAM_CHAT_ID": " \n"},
	} {
		_, err := Load(env(m))
		if err == nil || !strings.Contains(err.Error(), "TELEGRAM_BOT_TOKEN") || !strings.Contains(err.Error(), "TELEGRAM_CHAT_ID") {
			t.Errorf("%s: err = %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "abc") {
			t.Errorf("%s: token in error: %v", name, err)
		}
	}
	cfg, err := Load(env(map[string]string{"TELEGRAM_BOT_TOKEN": "123:abc\n", "TELEGRAM_CHAT_ID": " 42\n"}))
	if err != nil || cfg.TelegramBotToken != "123:abc" || cfg.TelegramChatID != "42" {
		t.Errorf("cfg = %+v, err = %v", cfg, err)
	}
}

func TestConfigKitsu(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil || !cfg.KitsuSync || cfg.KitsuAddonURL != "" || cfg.KitsuAddLimit != 50 {
		t.Errorf("defaults = %+v, err = %v", cfg, err)
	}
	cfg, err = Load(env(map[string]string{"KITSU_SYNC": "false", "KITSU_ADDON_URL": " https://addon.example.test/x/\n", "KITSU_ADD_LIMIT": "10"}))
	if err != nil || cfg.KitsuSync || cfg.KitsuAddonURL != "https://addon.example.test/x" || cfg.KitsuAddLimit != 10 {
		t.Errorf("cfg = %+v, err = %v", cfg, err)
	}
	for name, m := range map[string]map[string]string{
		"sync":       {"KITSU_SYNC": "maybe"},
		"limitZero":  {"KITSU_ADD_LIMIT": "0"},
		"limitWords": {"KITSU_ADD_LIMIT": "many"},
	} {
		_, err := Load(env(m))
		if err == nil || !strings.Contains(err.Error(), "KITSU_") {
			t.Errorf("%s: accepted %v, err = %v", name, m, err)
		}
	}
}
