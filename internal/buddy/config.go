package buddy

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type Config struct {
	Hostname              string                `json:"hostname"`
	AuthKey               string                `json:"auth_key,omitempty"`
	StateDir              string                `json:"state_dir"`
	DataDir               string                `json:"data_dir"`
	ListenAddr            string                `json:"listen_addr"`
	Serve                 ServeConfig           `json:"serve"`
	DefaultQuota          string                `json:"default_quota"`
	AppendOnly            bool                  `json:"append_only"`
	AllowUnknownUsers     bool                  `json:"allow_unknown_users"`
	AllowRepositoryDelete bool                  `json:"allow_repository_delete"`
	Users                 map[string]UserConfig `json:"users"`
}

type ServeConfig struct {
	Enabled   bool   `json:"enabled"`
	Hostname  string `json:"hostname"`
	HTTPSPort uint16 `json:"https_port"`
}

type UserConfig struct {
	Quota    string `json:"quota"`
	Disabled bool   `json:"disabled,omitempty"`
}

func DefaultConfig() Config {
	cfg := defaultConfig()
	cfg.applyDefaults()
	return cfg
}

func defaultConfig() Config {
	return Config{
		Hostname:          "restic-buddy",
		StateDir:          "./state/tsnet",
		DataDir:           "./data",
		ListenAddr:        ":8000",
		Serve:             ServeConfig{Enabled: true, HTTPSPort: 443},
		DefaultQuota:      "100GiB",
		AppendOnly:        true,
		AllowUnknownUsers: true,
		Users:             map[string]UserConfig{},
	}
}

func LoadConfig(path string) (Config, error) {
	cfg := defaultConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Config{}, err
	}
	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) applyDefaults() {
	if c.Users == nil {
		c.Users = map[string]UserConfig{}
	}
	if c.Serve.HTTPSPort == 0 {
		c.Serve.HTTPSPort = 443
	}
	if strings.TrimSpace(c.Serve.Hostname) == "" {
		c.Serve.Hostname = c.Hostname
	}
}

func (c Config) validate() error {
	if strings.TrimSpace(c.Hostname) == "" {
		return fmt.Errorf("hostname is required")
	}
	if strings.TrimSpace(c.StateDir) == "" {
		return fmt.Errorf("state_dir is required")
	}
	if strings.TrimSpace(c.DataDir) == "" {
		return fmt.Errorf("data_dir is required")
	}
	if strings.TrimSpace(c.ListenAddr) == "" {
		return fmt.Errorf("listen_addr is required")
	}
	if c.Serve.Enabled {
		if strings.TrimSpace(c.Serve.Hostname) == "" {
			return fmt.Errorf("serve.hostname is required when serve.enabled is true")
		}
		if c.Serve.HTTPSPort == 0 {
			return fmt.Errorf("serve.https_port is required when serve.enabled is true")
		}
	}
	if strings.TrimSpace(c.DefaultQuota) == "" {
		return fmt.Errorf("default_quota is required")
	}
	return nil
}

func (c Config) ServerOptions(identity IdentityProvider) (Options, error) {
	defaultQuota, err := ParseBytes(c.DefaultQuota)
	if err != nil {
		return Options{}, fmt.Errorf("default_quota: %w", err)
	}

	users := make(map[string]UserPolicy, len(c.Users))
	for login, uc := range c.Users {
		key := normalizeLogin(login)
		if key == "" {
			return Options{}, fmt.Errorf("empty user login in config")
		}
		quotaText := strings.TrimSpace(uc.Quota)
		if quotaText == "" {
			quotaText = c.DefaultQuota
		}
		quota, err := ParseBytes(quotaText)
		if err != nil {
			return Options{}, fmt.Errorf("quota for %s: %w", login, err)
		}
		users[key] = UserPolicy{
			QuotaBytes: quota,
			Disabled:   uc.Disabled,
		}
	}

	return Options{
		DataDir:               c.DataDir,
		DefaultQuotaBytes:     defaultQuota,
		AppendOnly:            c.AppendOnly,
		AllowUnknownUsers:     c.AllowUnknownUsers,
		AllowRepositoryDelete: c.AllowRepositoryDelete,
		Users:                 users,
		Identity:              identity,
	}, nil
}
