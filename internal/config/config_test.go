package config

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"maunium.net/go/mautrix/id"
)

const (
	sentinelPassword  = "SENTINEL-password"
	sentinelPickleKey = "SENTINEL-pickle-key"
	sentinelRecovery  = "SENTINEL-recovery-passphrase"
	sentinelAPIKey    = "SENTINEL-api-key"
	sentinelGitHubKey = "SENTINEL-github-key"
	sentinelLogsPass  = "SENTINEL-logs-password"
)

var validEnv = map[string]string{
	"MATRIX_HOMESERVER_URL":      "https://matrix.example.org",
	"MATRIX_USER_ID":             "@bot:example.org",
	"MATRIX_PASSWORD":            sentinelPassword,
	"MATRIX_ADMIN_USER_ID":       "@admin:example.org",
	"MATRIX_PICKLE_KEY":          sentinelPickleKey,
	"MATRIX_RECOVERY_PASSPHRASE": sentinelRecovery,
	"ANTHROPIC_API_KEY":          sentinelAPIKey,
	"GITHUB_APP_ID":              "7",
	"GITHUB_APP_PRIVATE_KEY":     sentinelGitHubKey,
	"GITHUB_OWNER":               "stoganet",
}

func TestLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{name: "valid", env: validEnv},
		{name: "http homeserver", env: with("MATRIX_HOMESERVER_URL", "http://synapse:8008")},
		{name: "homeserver with path", env: with("MATRIX_HOMESERVER_URL", "https://example.org/matrix/")},
		{name: "missing homeserver", env: without("MATRIX_HOMESERVER_URL"), wantErr: "MATRIX_HOMESERVER_URL"},
		{name: "homeserver without scheme", env: with("MATRIX_HOMESERVER_URL", "matrix.example.org"), wantErr: "MATRIX_HOMESERVER_URL"},
		{name: "homeserver with other scheme", env: with("MATRIX_HOMESERVER_URL", "ftp://matrix.example.org"), wantErr: "MATRIX_HOMESERVER_URL"},
		{name: "homeserver with credentials", env: with("MATRIX_HOMESERVER_URL", "https://u:"+sentinelPassword+"@matrix.example.org"), wantErr: "MATRIX_HOMESERVER_URL"},
		{name: "homeserver without hostname", env: with("MATRIX_HOMESERVER_URL", "https://:8008"), wantErr: "MATRIX_HOMESERVER_URL"},
		{name: "homeserver with port", env: with("MATRIX_HOMESERVER_URL", "https://matrix.example.org:8448")},
		{name: "homeserver with port out of range", env: with("MATRIX_HOMESERVER_URL", "https://matrix.example.org:99999"), wantErr: "MATRIX_HOMESERVER_URL"},
		{name: "unparsable homeserver", env: with("MATRIX_HOMESERVER_URL", "https://u:"+sentinelPassword+"@host:bad"), wantErr: "MATRIX_HOMESERVER_URL"},
		{name: "missing user ID", env: without("MATRIX_USER_ID"), wantErr: "MATRIX_USER_ID"},
		{name: "user ID without sigil", env: with("MATRIX_USER_ID", "bot:example.org"), wantErr: "MATRIX_USER_ID"},
		{name: "user ID without server", env: with("MATRIX_USER_ID", "@bot"), wantErr: "MATRIX_USER_ID"},
		{name: "user ID with trailing space", env: with("MATRIX_USER_ID", "@bot:example.org "), wantErr: "MATRIX_USER_ID"},
		{name: "user ID with space", env: with("MATRIX_USER_ID", "@b ot:example.org"), wantErr: "MATRIX_USER_ID"},
		{name: "user ID with port", env: with("MATRIX_USER_ID", "@bot:example.org:8448", "MATRIX_ADMIN_USER_ID", "@admin:example.org:8448")},
		{name: "user ID with trailing colon", env: with("MATRIX_USER_ID", "@bot:example.org:"), wantErr: "MATRIX_USER_ID"},
		{name: "user ID with only colons", env: with("MATRIX_USER_ID", "@bot::::"), wantErr: "MATRIX_USER_ID"},
		{name: "user ID too long", env: with("MATRIX_USER_ID", "@"+strings.Repeat("a", 250)+":example.org"), wantErr: "MATRIX_USER_ID"},
		{name: "user ID with uppercase", env: with("MATRIX_USER_ID", "@Bot:example.org"), wantErr: "MATRIX_USER_ID"},
		{name: "password in user ID", env: with("MATRIX_USER_ID", sentinelPassword), wantErr: "MATRIX_USER_ID"},
		{name: "missing password", env: without("MATRIX_PASSWORD"), wantErr: "MATRIX_PASSWORD"},
		{name: "empty password", env: with("MATRIX_PASSWORD", ""), wantErr: "MATRIX_PASSWORD"},
		{name: "missing admin", env: without("MATRIX_ADMIN_USER_ID"), wantErr: "MATRIX_ADMIN_USER_ID"},
		{name: "invalid admin", env: with("MATRIX_ADMIN_USER_ID", "admin"), wantErr: "MATRIX_ADMIN_USER_ID"},
		{name: "admin with uppercase", env: with("MATRIX_ADMIN_USER_ID", "@Admin:example.org"), wantErr: "MATRIX_ADMIN_USER_ID"},
		{name: "password in admin", env: with("MATRIX_ADMIN_USER_ID", sentinelPassword), wantErr: "MATRIX_ADMIN_USER_ID"},
		{name: "admin on another server", env: with("MATRIX_ADMIN_USER_ID", "@admin:other.example.org"), wantErr: "MATRIX_ADMIN_USER_ID"},
		{name: "admin is the bot", env: with("MATRIX_ADMIN_USER_ID", "@bot:example.org"), wantErr: "MATRIX_ADMIN_USER_ID"},
		{name: "missing pickle key", env: without("MATRIX_PICKLE_KEY"), wantErr: "MATRIX_PICKLE_KEY"},
		{name: "empty pickle key", env: with("MATRIX_PICKLE_KEY", ""), wantErr: "MATRIX_PICKLE_KEY"},
		{name: "missing recovery passphrase", env: without("MATRIX_RECOVERY_PASSPHRASE"), wantErr: "MATRIX_RECOVERY_PASSPHRASE"},
		{name: "empty recovery passphrase", env: with("MATRIX_RECOVERY_PASSPHRASE", ""), wantErr: "MATRIX_RECOVERY_PASSPHRASE"},
		{name: "missing API key", env: without("ANTHROPIC_API_KEY"), wantErr: "ANTHROPIC_API_KEY"},
		{name: "empty API key", env: with("ANTHROPIC_API_KEY", ""), wantErr: "ANTHROPIC_API_KEY"},
		{name: "missing GitHub App ID", env: without("GITHUB_APP_ID"), wantErr: "also set GITHUB_APP_ID"},
		{name: "missing GitHub owner", env: without("GITHUB_OWNER"), wantErr: "also set GITHUB_OWNER"},
		{name: "trusted bots", env: with("GITHUB_TRUSTED_BOTS", "coderabbitai[bot],renovate[bot]")},
		{name: "trusted bot that is not a bot", env: with("GITHUB_TRUSTED_BOTS", "someone"), wantErr: "GITHUB_TRUSTED_BOTS"},
		{name: "GitHub App ID not a number", env: with("GITHUB_APP_ID", "seven"), wantErr: "GITHUB_APP_ID"},
		{name: "GitHub App key pasted as the ID", env: with("GITHUB_APP_ID", sentinelGitHubKey), wantErr: "GITHUB_APP_ID"},
		{name: "GitHub owner ending in a hyphen", env: with("GITHUB_OWNER", "stoganet-"), wantErr: "GITHUB_OWNER"},
		{name: "GitHub App ID zero", env: with("GITHUB_APP_ID", "0"), wantErr: "GITHUB_APP_ID"},
		{name: "GitHub owner with a slash", env: with("GITHUB_OWNER", "stoganet/"), wantErr: "GITHUB_OWNER"},
		{name: "missing GitHub App key", env: without("GITHUB_APP_PRIVATE_KEY"), wantErr: "also set GITHUB_APP_PRIVATE_KEY"},
		{name: "empty GitHub App key", env: with("GITHUB_APP_PRIVATE_KEY", ""), wantErr: "also set GITHUB_APP_PRIVATE_KEY"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Load(tt.env)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %v, want it to contain %q", err, tt.wantErr)
				}
				for _, secret := range []string{sentinelPassword, sentinelPickleKey, sentinelRecovery, sentinelAPIKey, sentinelGitHubKey, sentinelLogsPass} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("Load() error leaks %q", secret)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.HomeserverURL != tt.env["MATRIX_HOMESERVER_URL"] ||
				string(got.UserID) != tt.env["MATRIX_USER_ID"] ||
				got.Password != tt.env["MATRIX_PASSWORD"] ||
				string(got.AdminUserID) != tt.env["MATRIX_ADMIN_USER_ID"] ||
				got.PickleKey != tt.env["MATRIX_PICKLE_KEY"] ||
				got.RecoveryPassphrase != tt.env["MATRIX_RECOVERY_PASSPHRASE"] ||
				got.AnthropicAPIKey != tt.env["ANTHROPIC_API_KEY"] ||
				got.GitHubAppID != AppID(7) ||
				got.GitHubAppKey != tt.env["GITHUB_APP_PRIVATE_KEY"] ||
				got.GitHubOwner != "stoganet" {
				t.Errorf("Load() = {%s %s %s %d}, want the values from the env", got.HomeserverURL, got.UserID, got.AdminUserID, got.GitHubAppID)
			}
		})
	}
}

func TestLoadDataDir(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "default", env: validEnv, want: "/data"},
		{name: "override", env: with("DATA_DIR", "/var/lib/stoga-bot"), want: "/var/lib/stoga-bot"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Load(tt.env)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.DataDir != tt.want {
				t.Errorf("DataDir = %q, want %q", got.DataDir, tt.want)
			}
		})
	}
}

func TestLoadWithoutGitHub(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{name: "no GitHub settings", env: withoutGitHub()},
		{name: "trusted bots without the App", env: withoutGitHub("GITHUB_TRUSTED_BOTS", "coderabbitai[bot]"), wantErr: "GITHUB_TRUSTED_BOTS"},
		{name: "read rooms without the App", env: withoutGitHub("GITHUB_READ_ROOMS", "!dev:example.org"), wantErr: "GITHUB_READ_ROOMS"},
		{name: "write rooms without the App", env: withoutGitHub("GITHUB_WRITE_ROOMS", "!dev:example.org"), wantErr: "GITHUB_WRITE_ROOMS"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Load(tt.env)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("Load() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.GitHub() {
				t.Error("GitHub() = true, want false without GitHub settings")
			}
		})
	}
}

func TestLoadGitHubRooms(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		env       map[string]string
		wantRead  []id.RoomID
		wantWrite []id.RoomID
		wantErr   string
	}{
		{name: "unset", env: validEnv},
		{name: "read and write rooms", env: with("GITHUB_READ_ROOMS", "!dev:example.org,!family:example.org", "GITHUB_WRITE_ROOMS", "!dev:example.org"),
			wantRead: []id.RoomID{"!dev:example.org", "!family:example.org"}, wantWrite: []id.RoomID{"!dev:example.org"}},
		{name: "room ID without server", env: with("GITHUB_READ_ROOMS", "!AbC-12_x"), wantRead: []id.RoomID{"!AbC-12_x"}},
		{name: "room ID without sigil", env: with("GITHUB_READ_ROOMS", "dev:example.org"), wantErr: "GITHUB_READ_ROOMS"},
		{name: "room alias", env: with("GITHUB_WRITE_ROOMS", "#dev:example.org"), wantErr: "GITHUB_WRITE_ROOMS"},
		{name: "room ID with space", env: with("GITHUB_READ_ROOMS", "!dev:example.org, !family:example.org"), wantErr: "GITHUB_READ_ROOMS"},
		{name: "empty entry", env: with("GITHUB_READ_ROOMS", "!dev:example.org", "GITHUB_WRITE_ROOMS", "!dev:example.org,"), wantErr: "GITHUB_WRITE_ROOMS"},
		{name: "read room listed twice", env: with("GITHUB_READ_ROOMS", "!dev:example.org,!dev:example.org"), wantErr: "GITHUB_READ_ROOMS"},
		{name: "write room listed twice", env: with("GITHUB_READ_ROOMS", "!dev:example.org", "GITHUB_WRITE_ROOMS", "!dev:example.org,!dev:example.org"), wantErr: "GITHUB_WRITE_ROOMS"},
		{name: "write room without read", env: with("GITHUB_READ_ROOMS", "!family:example.org", "GITHUB_WRITE_ROOMS", "!dev:example.org"), wantErr: "GITHUB_READ_ROOMS"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Load(tt.env)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("Load() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !slices.Equal(got.GitHubReadRooms, tt.wantRead) || !slices.Equal(got.GitHubWriteRooms, tt.wantWrite) {
				t.Errorf("rooms = %v, %v, want %v, %v", got.GitHubReadRooms, got.GitHubWriteRooms, tt.wantRead, tt.wantWrite)
			}
		})
	}
}

func TestLoadLogs(t *testing.T) {
	t.Parallel()
	logs := []string{"LOGS_URL", "http://logs.example.org:9428", "LOGS_USER", "stoga-bot", "LOGS_PASSWORD", sentinelLogsPass}
	tests := []struct {
		name      string
		env       map[string]string
		wantLogs  bool
		wantRooms []id.RoomID
		wantErr   string
	}{
		{name: "unset", env: validEnv},
		{name: "set", env: with(logs...), wantLogs: true},
		{name: "set with rooms", env: with(append(logs, "LOGS_ROOMS", "!ops:example.org")...), wantLogs: true, wantRooms: []id.RoomID{"!ops:example.org"}},
		{name: "https URL with path", env: with(append(logs, "LOGS_URL", "https://example.org/logs")...), wantLogs: true},
		{name: "without GitHub", env: withoutGitHub(logs...), wantLogs: true},
		{name: "URL only", env: with("LOGS_URL", "http://logs.example.org:9428"), wantErr: "LOGS_USER and LOGS_PASSWORD"},
		{name: "password only", env: with("LOGS_PASSWORD", sentinelLogsPass), wantErr: "LOGS_URL and LOGS_USER"},
		{name: "rooms without the login", env: with("LOGS_ROOMS", "!ops:example.org"), wantErr: "LOGS_ROOMS"},
		{name: "URL without scheme", env: with(append(logs, "LOGS_URL", "logs.example.org:9428")...), wantErr: "LOGS_URL"},
		{name: "URL with credentials", env: with(append(logs, "LOGS_URL", "http://u:"+sentinelLogsPass+"@logs.example.org")...), wantErr: "LOGS_URL"},
		{name: "URL with query", env: with(append(logs, "LOGS_URL", "http://logs.example.org/?x=1")...), wantErr: "LOGS_URL"},
		{name: "room alias", env: with(append(logs, "LOGS_ROOMS", "#ops:example.org")...), wantErr: "LOGS_ROOMS"},
		{name: "room listed twice", env: with(append(logs, "LOGS_ROOMS", "!ops:example.org,!ops:example.org")...), wantErr: "LOGS_ROOMS"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Load(tt.env)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("Load() error = %v, want it to contain %q", err, tt.wantErr)
				}
				if err != nil && strings.Contains(err.Error(), sentinelLogsPass) {
					t.Errorf("Load() error %q contains the password", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.Logs() != tt.wantLogs || !slices.Equal(got.LogsRooms, tt.wantRooms) {
				t.Errorf("Logs() = %v, rooms = %v; want %v, %v", got.Logs(), got.LogsRooms, tt.wantLogs, tt.wantRooms)
			}
		})
	}
}

func withoutGitHub(kv ...string) map[string]string {
	env := with(kv...)
	for _, k := range gitHubVars {
		delete(env, k)
	}
	return env
}

func with(kv ...string) map[string]string {
	env := maps.Clone(validEnv)
	for i := 0; i+1 < len(kv); i += 2 {
		env[kv[i]] = kv[i+1]
	}
	return env
}

func without(key string) map[string]string {
	env := maps.Clone(validEnv)
	delete(env, key)
	return env
}
