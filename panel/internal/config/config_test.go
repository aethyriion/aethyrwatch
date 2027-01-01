package config

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func environment(t *testing.T) {
	for k, v := range map[string]string{"PANEL_URL": "https://panel.example/", "SITE_ORIGIN": "https://example", "DATABASE_URL": "postgres://u:hidden-1@db/x",
		"AUDIT_KEY": strings.Repeat("hidden-2", 4), "OIDC_ISSUER": "https://auth.example/application/o/panel/", "OIDC_CLIENT_ID": "panel", "OIDC_CLIENT_SECRET": "hidden-3",
		"REGISTRY_USERNAME": "reader", "REGISTRY_TOKEN": "hidden-5"} {
		t.Setenv(k, v)
	}
}

func TestLoad(t *testing.T) {
	environment(t)
	file := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(file, []byte("hidden-4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OIDC_CLIENT_SECRET", "")
	t.Setenv("OIDC_CLIENT_SECRET_FILE", file)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.ClientSecret != "hidden-4" || c.RegistryUser != "reader" || c.RegistryToken != "hidden-5" || c.PanelURL != "https://panel.example" || c.Issuer != "https://auth.example/application/o/panel/" {
		t.Errorf("%+v", c)
	}
	// Catches: a secret in a log line, whichever way it is printed.
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "c", c)
	if text := fmt.Sprintf("%v %+v %#v %s", c, *c, c, log.String()); strings.Contains(text, "hidden") {
		t.Error("a secret is printed: ", text)
	}
}

func TestLoadRefuses(t *testing.T) {
	for name, value := range map[string]string{"PANEL_URL": "http://panel.example", "SITE_ORIGIN": "https://example/path", "AUDIT_KEY": "short", "OIDC_ISSUER": "", "TIMEZONE": "Nowhere/None",
		"BACKUP_BUCKET": "only this", "REGISTRY_USERNAME": "", "REGISTRY_TOKEN": "", "DATABASE_URL": "", "OIDC_CLIENT_SECRET_FILE": "/does/not/exist"} {
		t.Run(name, func(t *testing.T) {
			environment(t)
			t.Setenv(name, value)
			if name == "OIDC_CLIENT_SECRET_FILE" {
				t.Setenv("OIDC_CLIENT_SECRET", "")
			}
			if _, err := Load(); err == nil {
				t.Error("it was taken")
			} else if strings.Contains(err.Error(), "hidden") {
				t.Error("the error shows a secret")
			}
		})
	}
}
