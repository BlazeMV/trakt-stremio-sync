package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestOpenHidesPassword(t *testing.T) {
	for _, pw := range []string{"zq1%zz", "zq1/zq2@zq3", "zq1@zq2:zq3@", "zq1@zq2:9", "zq1:@zq2", "zq1 zq2", "zq1#zq2", "zq1?zq2", "5432/zq2", "/zq2", "zq1@zq2/zq3"} {
		_, err := Open(context.Background(), "postgres://sync:"+pw+"@postgres:5432/sync?sslmode=disable&connect_timeout=1")
		if err != nil && strings.Contains(err.Error(), "zq") {
			t.Errorf("password %q leaks: %v", pw, err)
		}
	}
}

func TestOpenValidURL(t *testing.T) {
	for _, pw := range []string{"0a1b2c", "a%40b"} {
		_, err := Open(context.Background(), "postgres://sync:"+pw+"@127.0.0.1:1/sync?sslmode=disable&connect_timeout=1")
		if err == nil || errors.Is(err, errBadURL) {
			t.Errorf("password %q: err = %v, want a connect error", pw, err)
		}
	}
}
