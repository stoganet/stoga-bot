package main

import (
	"bytes"
	"context"
	"maps"
	"strings"
	"testing"
)

const sentinelPassword = "SENTINEL-password"

var validEnv = map[string]string{
	"MATRIX_HOMESERVER_URL": "https://matrix.example.org",
	"MATRIX_USER_ID":        "@bot:example.org",
	"MATRIX_PASSWORD":       sentinelPassword,
	"MATRIX_ADMIN_USER_ID":  "@admin:example.org",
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
		{name: "stops on cancel", env: validEnv, wantStderr: "shutting down"},
		{name: "logs the bot user", env: validEnv, wantStderr: "user_id=@bot:example.org"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			var stdout, stderr bytes.Buffer

			err := run(ctx, tt.args, tt.env, &stdout, &stderr)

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
			if strings.Contains(stderr.String(), sentinelPassword) {
				t.Errorf("stderr leaks the password")
			}
			if err != nil && strings.Contains(err.Error(), sentinelPassword) {
				t.Errorf("run() error leaks the password")
			}
		})
	}
}

func withEnv(key, value string) map[string]string {
	env := maps.Clone(validEnv)
	env[key] = value
	return env
}
