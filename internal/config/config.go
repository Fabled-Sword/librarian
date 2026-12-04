// Package config holds the settings that must exist BEFORE the database does.
//
// That boundary is the whole design: anything an admin might
// want to tune lives in a DB row edited in the Settings UI, with no restart —
// so this package is deliberately tiny and is meant to stay that way. It
// answers exactly one question: how do I reach Postgres, and on what address do
// I listen while I find out?
//
// The pressure to add "just one more" setting here is constant, and every
// addition is a control the operator cannot reach from the running product.
// If a new field is genuinely bootstrap, it belongs. If it could be
// read from a table once the pool is open, it belongs in a table.
package config

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Prefix namespaces every variable, so a container sharing an environment with
// a sidecar cannot have its listen address changed by somebody else's LISTEN.
const Prefix = "FL_"

// Config is the bootstrap set. Four fields, and each one is here because it is
// needed before or independently of the database.
type Config struct {
	// DatabaseURL is the only required field. Postgres DSN.
	DatabaseURL string `yaml:"database_url"`
	// Listen is the HTTP bind address.
	Listen string `yaml:"listen"`
	// LogLevel: debug | info | warn | error.
	LogLevel string `yaml:"log_level"`
	// DataDir holds derived files the app generates and can regenerate — cover
	// thumbnails, and conversions of MOBI/AZW3 — and secret.key, the key the
	// credentials stored in the database are sealed with (internal/secret).
	// The key is the one file here that cannot be regenerated: without it,
	// readers link Hardcover again and an administrator enters the provider
	// API keys and the mail password again. Keep it with the data volume, and
	// apart from database backups. NOT the library: that lives in
	// root_folders rows, because a library path is operator-managed and can be
	// added, classified and removed at runtime.
	DataDir string `yaml:"data_dir"`
}

// Defaults are what a container gets with nothing configured but a database.
func Defaults() Config {
	return Config{
		Listen:   ":8080",
		LogLevel: "info",
		DataDir:  "/var/lib/fabledlibrarian",
	}
}

// Load reads defaults, then the YAML file if one exists, then the environment.
//
// Last writer wins, and the order is deliberate: a container image ships a
// file, an orchestrator overrides one value with an env var, and neither has to
// know about the other. A MISSING file is not an error — the common deployment
// has no file at all and configures everything through the environment.
func Load(path string) (Config, error) {
	cfg := Defaults()

	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			if err := yaml.Unmarshal(data, &cfg); err != nil {
				return cfg, fmt.Errorf("parse %s: %w", path, err)
			}
		case os.IsNotExist(err):
			// Expected. See above.
		default:
			return cfg, fmt.Errorf("read %s: %w", path, err)
		}
	}

	for _, f := range fields {
		v, err := lookup(f.name)
		if err != nil {
			return cfg, err
		}
		if v != "" {
			f.set(&cfg, v)
		}
	}

	if cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("no database configured: set %sDATABASE_URL (or %sDATABASE_URL_FILE, or database_url in the config file)", Prefix, Prefix)
	}
	return cfg, nil
}

// fields is the whole environment surface in one table, so Load and Known
// cannot disagree. A separately maintained list of names would drift the first
// time someone adds a field — and what reads Known is the test asserting that
// the deployment templates only set variables that exist, which is worth
// nothing if its list is stale.
var fields = []struct {
	name string
	set  func(*Config, string)
}{
	{"DATABASE_URL", func(c *Config, v string) { c.DatabaseURL = v }},
	{"LISTEN", func(c *Config, v string) { c.Listen = v }},
	{"LOG_LEVEL", func(c *Config, v string) { c.LogLevel = v }},
	{"DATA_DIR", func(c *Config, v string) { c.DataDir = v }},
}

// Known returns every variable Load reads, without the Prefix and without the
// _FILE suffix that lookup also accepts for each.
func Known() []string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.name
	}
	return names
}

// lookup reads FL_<name>, preferring the contents of FL_<name>_FILE when that
// is set.
//
// The _FILE form is what makes Docker Swarm and Kubernetes secrets usable: a
// secret arrives as a file at /run/secrets/<name>, never as an environment
// variable, and an app that can only read env vars forces the operator to put
// the database password in the stack file instead. Supported from the first
// commit on purpose — retrofitting it means changing the config surface after
// people have already written deployment files against it.
//
// Trailing whitespace is trimmed because a secret file almost always ends in a
// newline, and a DSN with a trailing \n fails to connect with an error that
// names neither the newline nor the file.
func lookup(name string) (string, error) {
	if p := os.Getenv(Prefix + name + "_FILE"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("read %s%s_FILE (%s): %w", Prefix, name, p, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return os.Getenv(Prefix + name), nil
}
