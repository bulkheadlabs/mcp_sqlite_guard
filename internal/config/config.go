// Package config loads and validates the mcp-sqlite-guard YAML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Transports supported by the server.
const (
	TransportStdio = "stdio"
	TransportHTTP  = "http"
)

// Defaults applied to omitted optional values.
const (
	DefaultTransport          = TransportStdio
	DefaultHTTPAddr           = "127.0.0.1:8082"
	DefaultBearerTokenEnv     = "MCP_AUTH_TOKEN"
	DefaultAuditDBPath        = "./mcp_audit.db"
	DefaultRateLimitPerMinute = 60
	DefaultMaxRows            = 100
	DefaultQueryTimeoutMS     = 2000
)

// Validation bounds.
const (
	MaxRowsLimit      = 1000
	MinQueryTimeoutMS = 100
	MaxQueryTimeoutMS = 60000
)

// Config is the full server configuration.
type Config struct {
	Server   Server   `yaml:"server"`
	Database Database `yaml:"database"`
	Health   *Health  `yaml:"health"` // nil: no get_pipeline_health tool
}

// Time formats for the :since parameter of health checks. Text formats must
// match how the column stores time exactly, because SQLite compares text
// byte by byte: "2026-11-17 13:00" sorts before "2026-11-17T12:00".
const (
	TimeUnixMS   = "unix_ms"  // Unix milliseconds (webhook-relay, llm-gateway)
	TimeUnix     = "unix"     // Unix seconds
	TimeDatetime = "datetime" // SQLite's datetime() text, UTC: 2006-01-02 15:04:05
	TimeISO8601  = "iso8601"  // RFC 3339, UTC: 2006-01-02T15:04:05Z
)

// Health configures the get_pipeline_health tool.
type Health struct {
	TimeFormat string        `yaml:"time_format"`
	Checks     []HealthCheck `yaml:"checks"`
}

// HealthCheck is one operator-authored read query. Its SQL may use the
// named parameter :since, the start of the requested window.
type HealthCheck struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	SQL         string `yaml:"sql"`
}

// Server holds transport, auth and audit settings.
type Server struct {
	Transport          string `yaml:"transport"`
	HTTPAddr           string `yaml:"http_addr"`
	BearerTokenEnv     string `yaml:"bearer_token_env"`
	AuditDBPath        string `yaml:"audit_db_path"`
	RateLimitPerMinute *int   `yaml:"rate_limit_per_minute"`
}

// RateLimit returns the tools/call limit per minute; 0 means unlimited.
func (s Server) RateLimit() int {
	if s.RateLimitPerMinute == nil {
		return DefaultRateLimitPerMinute
	}
	return *s.RateLimitPerMinute
}

// Database holds the target database policy.
type Database struct {
	TargetDBPath   string   `yaml:"target_db_path"`
	MaxRows        int      `yaml:"max_rows"`
	QueryTimeoutMS int      `yaml:"query_timeout_ms"`
	AllowedTables  []string `yaml:"allowed_tables"`
	MaskedColumns  []string `yaml:"masked_columns"`
	PIIRedaction   *bool    `yaml:"pii_redaction"`
}

// PIIRedactionEnabled reports whether regex PII scrubbing is on (default true).
func (d Database) PIIRedactionEnabled() bool {
	return d.PIIRedaction == nil || *d.PIIRedaction
}

// Load reads, defaults and validates the config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	return Parse(data, path)
}

// Parse decodes, defaults and validates a config document; name is used in
// error messages.
func Parse(data []byte, name string) (*Config, error) {
	// Numeric defaults are set before decoding so that an explicit value,
	// including 0, always overrides them and is then range-checked.
	cfg := Config{Database: Database{MaxRows: DefaultMaxRows, QueryTimeoutMS: DefaultQueryTimeoutMS}}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse config %s: %w", name, err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", name, err)
	}
	return &cfg, nil
}

// applyDefaults fills empty string settings; an empty string means "unset".
func (c *Config) applyDefaults() {
	s := &c.Server
	if s.Transport == "" {
		s.Transport = DefaultTransport
	}
	if s.HTTPAddr == "" {
		s.HTTPAddr = DefaultHTTPAddr
	}
	if s.BearerTokenEnv == "" {
		s.BearerTokenEnv = DefaultBearerTokenEnv
	}
	if s.AuditDBPath == "" {
		s.AuditDBPath = DefaultAuditDBPath
	}
	if c.Health != nil && c.Health.TimeFormat == "" {
		c.Health.TimeFormat = TimeUnixMS
	}
}

// Validate checks the configuration for unsafe or inconsistent values.
func (c *Config) Validate() error {
	var errs []error
	if err := validateTransport(c.Server.Transport); err != nil {
		errs = append(errs, err)
	}
	if c.Server.RateLimit() < 0 {
		errs = append(errs, fmt.Errorf("server.rate_limit_per_minute must be >= 0, got %d", c.Server.RateLimit()))
	}
	d := c.Database
	if strings.TrimSpace(d.TargetDBPath) == "" {
		errs = append(errs, errors.New("database.target_db_path is required"))
	}
	if d.MaxRows < 1 || d.MaxRows > MaxRowsLimit {
		errs = append(errs, fmt.Errorf("database.max_rows must be in 1..%d, got %d", MaxRowsLimit, d.MaxRows))
	}
	if d.QueryTimeoutMS < MinQueryTimeoutMS || d.QueryTimeoutMS > MaxQueryTimeoutMS {
		errs = append(errs, fmt.Errorf("database.query_timeout_ms must be in %d..%d, got %d", MinQueryTimeoutMS, MaxQueryTimeoutMS, d.QueryTimeoutMS))
	}
	if len(d.AllowedTables) == 0 {
		errs = append(errs, errors.New("database.allowed_tables must list at least one table"))
	}
	allowed := make(map[string]bool, len(d.AllowedTables))
	for _, t := range d.AllowedTables {
		key := strings.ToLower(strings.TrimSpace(t))
		if key == "" {
			errs = append(errs, errors.New("database.allowed_tables contains an empty name"))
			continue
		}
		if allowed[key] {
			errs = append(errs, fmt.Errorf("database.allowed_tables contains duplicate %q", t))
		}
		allowed[key] = true
	}
	for _, mc := range d.MaskedColumns {
		table, _, ok := splitMasked(mc)
		if !ok {
			errs = append(errs, fmt.Errorf("database.masked_columns entry %q must be in table.column form", mc))
			continue
		}
		if !allowed[table] {
			errs = append(errs, fmt.Errorf("database.masked_columns entry %q refers to a table that is not in allowed_tables", mc))
		}
	}
	if c.Health != nil {
		errs = append(errs, c.Health.validate()...)
	}
	return errors.Join(errs...)
}

// checkName is what a health check name may look like: it becomes a JSON key
// and part of "<check>.<column>" in pii_redacted_fields.
var checkName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (h *Health) validate() []error {
	var errs []error
	switch h.TimeFormat {
	case TimeUnixMS, TimeUnix, TimeDatetime, TimeISO8601:
	default:
		errs = append(errs, fmt.Errorf("health.time_format must be %q, %q, %q or %q, got %q", TimeUnixMS, TimeUnix, TimeDatetime, TimeISO8601, h.TimeFormat))
	}
	if len(h.Checks) == 0 {
		errs = append(errs, errors.New("health.checks must list at least one check"))
	}
	seen := map[string]bool{}
	for i, c := range h.Checks {
		if c.Name == "" {
			errs = append(errs, fmt.Errorf("health check %d: name is required", i+1))
			continue
		}
		if !checkName.MatchString(c.Name) {
			errs = append(errs, fmt.Errorf("health check %q: name must be lower-case letters, digits and _ (at most 64)", c.Name))
		}
		key := strings.ToLower(c.Name)
		if seen[key] {
			errs = append(errs, fmt.Errorf("health.checks: duplicate check name %q", c.Name))
		}
		seen[key] = true
		if strings.TrimSpace(c.SQL) == "" {
			errs = append(errs, fmt.Errorf("health check %q: sql is required", c.Name))
		}
	}
	return errs
}

// SetTransport overrides the configured transport (used by the -transport flag).
func (c *Config) SetTransport(t string) error {
	if err := validateTransport(t); err != nil {
		return err
	}
	c.Server.Transport = t
	return nil
}

func validateTransport(t string) error {
	if t != TransportStdio && t != TransportHTTP {
		return fmt.Errorf("transport must be %q or %q, got %q", TransportStdio, TransportHTTP, t)
	}
	return nil
}

// splitMasked splits "table.column" into lower-cased parts.
func splitMasked(s string) (table, column string, ok bool) {
	table, column, ok = strings.Cut(strings.TrimSpace(s), ".")
	if !ok || table == "" || column == "" || strings.Contains(column, ".") {
		return "", "", false
	}
	return strings.ToLower(table), strings.ToLower(column), true
}

// MaskedSet is a case-insensitive lookup of masked table columns.
type MaskedSet map[string]map[string]bool

// Has reports whether table.column is masked.
func (m MaskedSet) Has(table, column string) bool {
	return m[strings.ToLower(table)][strings.ToLower(column)]
}

// MaskedSet returns the masked columns indexed by table. Entries are assumed
// to be valid (Validate has passed).
func (d Database) MaskedSet() MaskedSet {
	m := MaskedSet{}
	for _, mc := range d.MaskedColumns {
		table, column, ok := splitMasked(mc)
		if !ok {
			continue
		}
		if m[table] == nil {
			m[table] = map[string]bool{}
		}
		m[table][column] = true
	}
	return m
}
