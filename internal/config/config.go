package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/caarlos0/env/v11"
	"maunium.net/go/mautrix/id"
)

type Config struct {
	HomeserverURL      string      `env:"MATRIX_HOMESERVER_URL,required,notEmpty"`
	UserID             id.UserID   `env:"MATRIX_USER_ID,required,notEmpty"`
	Password           string      `env:"MATRIX_PASSWORD,required,notEmpty"`
	AdminUserID        id.UserID   `env:"MATRIX_ADMIN_USER_ID,required,notEmpty"`
	PickleKey          string      `env:"MATRIX_PICKLE_KEY,required,notEmpty"`
	RecoveryPassphrase string      `env:"MATRIX_RECOVERY_PASSPHRASE,required,notEmpty"`
	AnthropicAPIKey    string      `env:"ANTHROPIC_API_KEY,required,notEmpty"`
	GitHubAppID        AppID       `env:"GITHUB_APP_ID"`
	GitHubAppKey       string      `env:"GITHUB_APP_PRIVATE_KEY"`
	GitHubOwner        string      `env:"GITHUB_OWNER"`
	GitHubTrustedBots  []string    `env:"GITHUB_TRUSTED_BOTS"`
	GitHubReadRooms    []id.RoomID `env:"GITHUB_READ_ROOMS"`
	GitHubWriteRooms   []id.RoomID `env:"GITHUB_WRITE_ROOMS"`
	LogsURL            string      `env:"LOGS_URL"`
	LogsUser           string      `env:"LOGS_USER"`
	LogsPassword       string      `env:"LOGS_PASSWORD"`
	LogsRooms          []id.RoomID `env:"LOGS_ROOMS"`
	DataDir            string      `env:"DATA_DIR" envDefault:"/data"`
}

// GitHub reports whether the GitHub tools are configured. Load makes sure they are configured fully or not at all.
func (c Config) GitHub() bool { return c.GitHubAppID != 0 }

// Logs reports whether the log tools are configured. Load makes sure they are configured fully or not at all.
func (c Config) Logs() bool { return c.LogsURL != "" }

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

var (
	gitHubOwner = regexp.MustCompile(`^[A-Za-z0-9](?:-?[A-Za-z0-9]){0,38}$`)
	gitHubBot   = regexp.MustCompile(`^[A-Za-z0-9](?:-?[A-Za-z0-9]){0,38}\[bot\]$`)
	// Newer room versions have no server part in the room ID, so only the sigil and the characters are checked.
	roomID = regexp.MustCompile(`^![A-Za-z0-9._~:-]+$`)
)

var (
	gitHubVars = []string{"GITHUB_APP_ID", "GITHUB_APP_PRIVATE_KEY", "GITHUB_OWNER"}
	logsVars   = []string{"LOGS_URL", "LOGS_USER", "LOGS_PASSWORD"}
)

func Load(environ map[string]string) (Config, error) {
	cfg, err := env.ParseAsWithOptions[Config](env.Options{Environment: environ})
	if err != nil {
		return Config{}, fmt.Errorf("parse environment: %w", err)
	}
	if !validURL(cfg.HomeserverURL) {
		return Config{}, errors.New("MATRIX_HOMESERVER_URL must be an http or https URL without credentials")
	}
	// The library's errors quote the value, so they are not wrapped.
	if _, _, err := cfg.UserID.ParseAndValidateStrict(); err != nil {
		return Config{}, errors.New("MATRIX_USER_ID is not a valid Matrix user ID")
	}
	if _, _, err := cfg.AdminUserID.ParseAndValidateStrict(); err != nil {
		return Config{}, errors.New("MATRIX_ADMIN_USER_ID is not a valid Matrix user ID")
	}
	if err := checkGitHub(environ, cfg); err != nil {
		return Config{}, err
	}
	if err := checkLogs(environ, cfg); err != nil {
		return Config{}, err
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

// checkGitHub refuses a half-configured GitHub App, which would otherwise start the bot without its code tools.
func checkGitHub(environ map[string]string, cfg Config) error {
	set, missing := setAndMissing(environ, gitHubVars)
	if len(set) == 0 {
		for _, v := range []string{"GITHUB_TRUSTED_BOTS", "GITHUB_READ_ROOMS", "GITHUB_WRITE_ROOMS"} {
			if environ[v] != "" {
				return fmt.Errorf("%s needs the GitHub App to be configured", v)
			}
		}
		return nil
	}
	if len(missing) > 0 {
		return fmt.Errorf("the GitHub App is configured only in part; also set %s", strings.Join(missing, " and "))
	}
	if !gitHubOwner.MatchString(cfg.GitHubOwner) {
		return errors.New("GITHUB_OWNER must be a GitHub organization name")
	}
	for _, b := range cfg.GitHubTrustedBots {
		if !gitHubBot.MatchString(b) {
			return errors.New("GITHUB_TRUSTED_BOTS must be a comma-separated list of bot logins such as coderabbitai[bot]")
		}
	}
	if !validRooms(cfg.GitHubReadRooms) {
		return errors.New("GITHUB_READ_ROOMS must be a comma-separated list of different room IDs such as !dev:example.org")
	}
	if !validRooms(cfg.GitHubWriteRooms) {
		return errors.New("GITHUB_WRITE_ROOMS must be a comma-separated list of different room IDs such as !dev:example.org")
	}
	for _, r := range cfg.GitHubWriteRooms {
		if !slices.Contains(cfg.GitHubReadRooms, r) {
			return errors.New("every room in GITHUB_WRITE_ROOMS must also be in GITHUB_READ_ROOMS")
		}
	}
	return nil
}

// checkLogs refuses a half-configured log server, which would otherwise start the bot without its log tools.
func checkLogs(environ map[string]string, cfg Config) error {
	set, missing := setAndMissing(environ, logsVars)
	if len(set) == 0 {
		if environ["LOGS_ROOMS"] != "" {
			return errors.New("LOGS_ROOMS needs LOGS_URL, LOGS_USER and LOGS_PASSWORD")
		}
		return nil
	}
	if len(missing) > 0 {
		return fmt.Errorf("the log server is configured only in part; also set %s", strings.Join(missing, " and "))
	}
	if !validURL(cfg.LogsURL) {
		return errors.New("LOGS_URL must be an http or https URL without credentials, query or fragment")
	}
	if !validRooms(cfg.LogsRooms) {
		return errors.New("LOGS_ROOMS must be a comma-separated list of different room IDs such as !ops:example.org")
	}
	return nil
}

func setAndMissing(environ map[string]string, vars []string) (set, missing []string) {
	for _, v := range vars {
		if environ[v] != "" {
			set = append(set, v)
		} else {
			missing = append(missing, v)
		}
	}
	return set, missing
}

func validRooms(rooms []id.RoomID) bool {
	seen := make(map[id.RoomID]bool, len(rooms))
	for _, r := range rooms {
		if !roomID.MatchString(string(r)) || seen[r] {
			return false
		}
		seen[r] = true
	}
	return true
}

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		return err == nil && n >= 1 && n <= 65535
	}
	return true
}
