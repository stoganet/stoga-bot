package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"maps"
	"os"
	"strings"
	"testing"
)

const (
	sentinelPassword  = "SENTINEL-password"
	sentinelPickleKey = "SENTINEL-pickle-key"
	sentinelRecovery  = "SENTINEL-recovery-passphrase"
	sentinelAPIKey    = "SENTINEL-api-key"
	sentinelGitHubKey = "SENTINEL-github-key"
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
	"GITHUB_APP_PRIVATE_KEY":     testPEMKey(),
	"GITHUB_OWNER":               "stoganet",
}

// testPEMKey is a throwaway RSA key, so the GitHub client can be built.
func testPEMKey() string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err) // Key generation only fails if the system's random source is broken.
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

func TestRun(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		args       []string
		env        map[string]string
		wantErr    string
		wantStdout string
		wantStderr string
	}{
		{name: "version", args: []string{"-version"}, wantStdout: "stoga-bot dev\n"},
		{name: "help", args: []string{"-h"}, wantStderr: "-version"},
		{name: "unknown flag", args: []string{"-nope"}, wantErr: "parse flags"},
		{name: "invalid config", env: map[string]string{}, wantErr: "load config"},
		{name: "invalid config keeps the password out", env: withEnv("MATRIX_USER_ID", sentinelPassword), wantErr: "load config"},
		{name: "invalid homeserver keeps the password out", env: withEnv("MATRIX_HOMESERVER_URL", "https://u:"+sentinelPassword+"@host:bad"), wantErr: "load config"},
		{name: "stops on cancel", env: validEnv, wantStderr: `"message":"shutting down"`},
		{name: "logs the bot user", env: validEnv, wantStderr: `"user_id":"@bot:example.org"`},
		{name: "logs that GitHub is on", env: validEnv, wantStderr: `"github":true`},
		{name: "starts without GitHub", env: withoutEnv("GITHUB_APP_ID", "GITHUB_APP_PRIVATE_KEY", "GITHUB_OWNER"), wantStderr: `"github":false`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			var stdout, stderr bytes.Buffer
			env := maps.Clone(tt.env)
			if env != nil {
				env["DATA_DIR"] = t.TempDir()
			}

			err := run(ctx, tt.args, env, &stdout, &stderr)

			if tt.wantErr == "" && err != nil {
				t.Fatalf("run() error = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("run() error = %v, want it to contain %q", err, tt.wantErr)
			}
			if tt.wantStdout != "" && stdout.String() != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
			for _, secret := range []string{sentinelPassword, sentinelPickleKey, sentinelRecovery, sentinelAPIKey, sentinelGitHubKey} {
				if strings.Contains(stderr.String(), secret) {
					t.Errorf("stderr leaks %q", secret)
				}
				if err != nil && strings.Contains(err.Error(), secret) {
					t.Errorf("run() error leaks %q", secret)
				}
			}
		})
	}
}

func withEnv(key, value string) map[string]string {
	env := maps.Clone(validEnv)
	env[key] = value
	return env
}

func TestPEMKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "real newlines", in: "-----BEGIN KEY-----\nabc\n-----END KEY-----\n", want: "-----BEGIN KEY-----\nabc\n-----END KEY-----\n"},
		{name: "escaped newlines", in: `-----BEGIN KEY-----\nabc\n-----END KEY-----`, want: "-----BEGIN KEY-----\nabc\n-----END KEY-----"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := string(pemKey(tt.in)); got != tt.want {
				t.Errorf("pemKey() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRunStopsOnInvalidGitHubKey(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	env := withEnv("GITHUB_APP_PRIVATE_KEY", sentinelGitHubKey)
	env["DATA_DIR"] = dataDir
	var stdout, stderr bytes.Buffer

	err := run(t.Context(), nil, env, &stdout, &stderr)

	if err == nil || !strings.Contains(err.Error(), "github app key") {
		t.Fatalf("run() error = %v, want the GitHub key error", err)
	}
	if strings.Contains(err.Error(), sentinelGitHubKey) || strings.Contains(stderr.String(), sentinelGitHubKey) {
		t.Errorf("error or log contains the GitHub key: %v / %s", err, stderr.String())
	}
	if entries, err := os.ReadDir(dataDir); err != nil || len(entries) != 0 {
		t.Errorf("data dir entries = %v, %v; want none, the key is checked before the database", entries, err)
	}
}

func withoutEnv(keys ...string) map[string]string {
	env := maps.Clone(validEnv)
	for _, k := range keys {
		delete(env, k)
	}
	return env
}
