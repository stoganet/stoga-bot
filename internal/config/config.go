package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"

	"github.com/caarlos0/env/v11"
	"maunium.net/go/mautrix/id"
)

type Config struct {
	HomeserverURL      string    `env:"MATRIX_HOMESERVER_URL,required,notEmpty"`
	UserID             id.UserID `env:"MATRIX_USER_ID,required,notEmpty"`
	Password           string    `env:"MATRIX_PASSWORD,required,notEmpty"`
	AdminUserID        id.UserID `env:"MATRIX_ADMIN_USER_ID,required,notEmpty"`
	PickleKey          string    `env:"MATRIX_PICKLE_KEY,required,notEmpty"`
	RecoveryPassphrase string    `env:"MATRIX_RECOVERY_PASSPHRASE,required,notEmpty"`
	AnthropicAPIKey    string    `env:"ANTHROPIC_API_KEY,required,notEmpty"`
	GitHubAppID        AppID     `env:"GITHUB_APP_ID,required,notEmpty"`
	GitHubAppKey       string    `env:"GITHUB_APP_PRIVATE_KEY,required,notEmpty"`
	GitHubOwner        string    `env:"GITHUB_OWNER" envDefault:"stoganet"`
	DataDir            string    `env:"DATA_DIR" envDefault:"/data"`
}

// AppID is a GitHub App ID. Its parse error never quotes the value, which could be a key pasted into the wrong
// variable.
type AppID int64

func (a *AppID) UnmarshalText(text []byte) error {
	n, err := strconv.ParseInt(string(text), 10, 64)
	if err != nil || n <= 0 {
		return errors.New("GITHUB_APP_ID must be a positive number")
	}
	*a = AppID(n)
	return nil
}

var gitHubOwner = regexp.MustCompile(`^[A-Za-z0-9](?:-?[A-Za-z0-9]){0,38}$`)

func Load(environ map[string]string) (Config, error) {
	cfg, err := env.ParseAsWithOptions[Config](env.Options{Environment: environ})
	if err != nil {
		return Config{}, fmt.Errorf("parse environment: %w", err)
	}
	if !validHomeserverURL(cfg.HomeserverURL) {
		return Config{}, errors.New("MATRIX_HOMESERVER_URL must be an http or https URL without credentials")
	}
	// The library's errors quote the value, so they are not wrapped.
	if _, _, err := cfg.UserID.ParseAndValidateStrict(); err != nil {
		return Config{}, errors.New("MATRIX_USER_ID is not a valid Matrix user ID")
	}
	if _, _, err := cfg.AdminUserID.ParseAndValidateStrict(); err != nil {
		return Config{}, errors.New("MATRIX_ADMIN_USER_ID is not a valid Matrix user ID")
	}
	if !gitHubOwner.MatchString(cfg.GitHubOwner) {
		return Config{}, errors.New("GITHUB_OWNER must be a GitHub organization name")
	}
	if cfg.AdminUserID == cfg.UserID {
		return Config{}, errors.New("MATRIX_ADMIN_USER_ID must not be the bot itself")
	}
	// The bot serves only users on its own server and the join cutoff also relies on one server clock.
	if cfg.AdminUserID.Homeserver() != cfg.UserID.Homeserver() {
		return Config{}, errors.New("MATRIX_ADMIN_USER_ID must be on the same server as MATRIX_USER_ID")
	}
	return cfg, nil
}

func validHomeserverURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		return err == nil && n >= 1 && n <= 65535
	}
	return true
}
