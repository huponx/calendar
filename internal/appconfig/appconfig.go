// Package appconfig is the environment configuration of the calendar service.
package appconfig

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/huponx/gocommon/config"
)

// Calendar is the configuration of the gRPC server. Every variable has the prefix CALENDAR_ except the shared
// blocks of gocommon (HOST, PORT, LOG_*, POSTGRES_*, METRICS_ADDR).
type Calendar struct {
	config.Log
	config.Postgres
	config.Metrics
	// GRPCTLS: the certificate calendar serves gRPC with and the CA it trusts when it dials identity securely.
	config.GRPCTLS

	Host            string        `env:"HOST" envDefault:"0.0.0.0"`
	Port            int           `env:"PORT" envDefault:"9090"`
	ShutdownTimeout time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"15s"`

	// Issuer, JWKSURL and AuthAudience verify the tokens identity issues for this service.
	Issuer       string `env:"CALENDAR_ISSUER,required"`
	JWKSURL      string `env:"CALENDAR_JWKS_URL,required"`
	AuthAudience string `env:"CALENDAR_AUTH_AUDIENCE" envDefault:"calendar"`

	// IdentityAddr is where the permissions of this service are registered (permissions.proto), as the service
	// itself (a client with the role service_registrar). Empty: not registered, a warning is logged.
	IdentityAddr           string        `env:"CALENDAR_IDENTITY_ADDR"`
	IdentityInsecure       bool          `env:"CALENDAR_IDENTITY_INSECURE" envDefault:"true"`
	IdentityAudience       string        `env:"CALENDAR_IDENTITY_AUDIENCE" envDefault:"identity"`
	TokenURL               string        `env:"CALENDAR_TOKEN_URL"`
	ClientID               string        `env:"CALENDAR_CLIENT_ID"`
	ClientSecret           string        `env:"CALENDAR_CLIENT_SECRET"`
	PermissionsSyncTimeout time.Duration `env:"PERMISSIONS_SYNC_TIMEOUT" envDefault:"2m"`
}

// Addr is the gRPC listen address.
func (c Calendar) Addr() string { return fmt.Sprintf("%s:%d", c.Host, c.Port) }

// IsLocal reports a local development run (reflection on, http JWKS allowed).
func (c Calendar) IsLocal() bool { return strings.EqualFold(c.Env, "local") }

// Validate rejects settings that would start the service unsafely or uselessly.
func (c Calendar) Validate() error {
	if err := config.ValidatePort(c.Port); err != nil {
		return err
	}
	if strings.TrimSpace(c.AuthAudience) == "" {
		return fmt.Errorf("CALENDAR_AUTH_AUDIENCE must not be blank")
	}
	if !c.IsLocal() && !strings.HasPrefix(c.Issuer, "https://") {
		return fmt.Errorf("CALENDAR_ISSUER must be https outside ENV=local")
	}
	if u, err := url.Parse(c.JWKSURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("CALENDAR_JWKS_URL must be an http(s) URL, got %q", c.JWKSURL)
	}
	if c.IdentityAddr != "" {
		if strings.TrimSpace(c.IdentityAudience) == "" || strings.TrimSpace(c.ClientID) == "" || strings.TrimSpace(c.ClientSecret) == "" {
			return fmt.Errorf("CALENDAR_IDENTITY_ADDR needs CALENDAR_CLIENT_ID, CALENDAR_CLIENT_SECRET and CALENDAR_IDENTITY_AUDIENCE")
		}
		if u, err := url.Parse(c.TokenURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("CALENDAR_TOKEN_URL must be an http(s) URL, got %q", c.TokenURL)
		}
	}
	return nil
}
