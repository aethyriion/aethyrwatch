// Package config reads the panel's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// Secret is a value that no log or error may show.
type Secret string

func (Secret) String() string               { return "[secret]" }
func (Secret) GoString() string             { return "[secret]" }
func (Secret) MarshalText() ([]byte, error) { return []byte("[secret]"), nil }

// Config is everything the panel can be told.
type Config struct {
	Listen        string // the site and its API
	MetricsListen string // /metrics, /healthz and /readyz
	PanelURL      string // the origin that browsers use, such as https://panel.example
	SiteOrigin    string // the public site, which may read the public status
	MetricsURL    string // Grafana, for the links to a player's history; empty: none
	DatabaseURL   Secret
	AuditKey      Secret // keys the audit log's chain
	Issuer        string
	ClientID      string
	ClientSecret  Secret
	Repository    string // the server image, such as ghcr.io/owner/name
	Source        string // GitHub, owner/name: where imports are proposed; may be empty
	RegistryUser  string // for an image that is not public, with RegistryToken; empty: none
	RegistryToken Secret
	ClientIP      string // the header in which the proxy names the client; empty: the connection's own address
	Location      *time.Location
	Store         BackupStore
}

// BackupStore is the S3 bucket for backups. It is empty when there is none.
type BackupStore struct {
	Endpoint string // https://<account>.r2.cloudflarestorage.com
	Bucket   string
	KeyID    string
	Key      Secret
}

// Load reads the environment. NAME_FILE names a file that holds NAME, as with a mounted secret.
func Load() (*Config, error) {
	var errs []error
	get := func(name, otherwise string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		if path := os.Getenv(name + "_FILE"); path != "" {
			raw, err := os.ReadFile(path)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s_FILE: %w", name, err))
				return ""
			}
			if v := strings.TrimSpace(string(raw)); v != "" {
				return v
			}
		}
		return otherwise
	}
	need := func(name string) string {
		v := get(name, "")
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is not set", name))
		}
		return v
	}
	c := &Config{
		Listen:        get("LISTEN", ":8080"),
		MetricsListen: get("METRICS_LISTEN", ":9090"),
		PanelURL:      strings.TrimSuffix(need("PANEL_URL"), "/"),
		SiteOrigin:    strings.TrimSuffix(need("SITE_ORIGIN"), "/"),
		MetricsURL:    strings.TrimSuffix(get("METRICS_URL", ""), "/"),
		DatabaseURL:   Secret(need("DATABASE_URL")),
		AuditKey:      Secret(need("AUDIT_KEY")),
		Issuer:        need("OIDC_ISSUER"),
		ClientID:      need("OIDC_CLIENT_ID"),
		ClientSecret:  Secret(need("OIDC_CLIENT_SECRET")),
		Repository:    get("IMAGE_REPOSITORY", "ghcr.io/aethyriion/aethyrwatch-server"),
		Source:        get("SOURCE_REPOSITORY", ""),
		RegistryUser:  get("REGISTRY_USERNAME", ""),
		RegistryToken: Secret(get("REGISTRY_TOKEN", "")),
		ClientIP:      get("CLIENT_IP_HEADER", ""),
		Store: BackupStore{Endpoint: strings.TrimSuffix(get("BACKUP_ENDPOINT", ""), "/"), Bucket: get("BACKUP_BUCKET", ""),
			KeyID: get("BACKUP_ACCESS_KEY_ID", ""), Key: Secret(get("BACKUP_SECRET_ACCESS_KEY", ""))},
	}
	var err error
	if c.Location, err = time.LoadLocation(get("TIMEZONE", "UTC")); err != nil {
		errs = append(errs, fmt.Errorf("TIMEZONE: %w", err))
	}
	if c.AuditKey != "" && len(c.AuditKey) < 32 {
		errs = append(errs, errors.New("AUDIT_KEY is shorter than 32 characters"))
	}
	for name, v := range map[string]string{"PANEL_URL": c.PanelURL, "SITE_ORIGIN": c.SiteOrigin, "METRICS_URL": c.MetricsURL, "OIDC_ISSUER": c.Issuer, "BACKUP_ENDPOINT": c.Store.Endpoint} {
		if err := checkURL(v, name == "OIDC_ISSUER"); v != "" && err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	if (c.RegistryUser == "") != (c.RegistryToken == "") {
		errs = append(errs, errors.New("a private image needs both REGISTRY_USERNAME and REGISTRY_TOKEN, and a public one neither"))
	}
	s := c.Store
	if parts := []bool{s.Endpoint != "", s.Bucket != "", s.KeyID != "", s.Key != ""}; parts[0] != parts[1] || parts[1] != parts[2] || parts[2] != parts[3] {
		errs = append(errs, errors.New("the backup store needs all of BACKUP_ENDPOINT, BACKUP_BUCKET, BACKUP_ACCESS_KEY_ID and BACKUP_SECRET_ACCESS_KEY, or none"))
	}
	return c, errors.Join(errs...)
}

// checkURL wants https, or http on this machine alone, as in the development mode.
func checkURL(raw string, path bool) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return errors.New("is not a plain address")
	case u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "127.0.0.1"):
		return errors.New("must begin with https://")
	case !path && u.Path != "":
		return errors.New("must have no path")
	}
	return nil
}
