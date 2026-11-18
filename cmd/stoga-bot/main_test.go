package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

const (
	sentinelAPIKey   = "sk-ant-SENTINEL"
	sentinelBotToken = "123456:SENTINEL"
	sentinelUserID   = "987654321"
)

var validEnv = map[string]string{
	"ANTHROPIC_API_KEY":         sentinelAPIKey,
	"TELEGRAM_BOT_TOKEN":        sentinelBotToken,
	"TELEGRAM_ALLOWED_USER_IDS": sentinelUserID,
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
		{name: "stops on cancel", env: validEnv, wantStderr: "shutting down"},
		{name: "logs model and user count", env: validEnv, wantStderr: "model=claude-haiku-5-5 allowed_users=1"},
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
			for _, secret := range []string{sentinelAPIKey, sentinelBotToken, sentinelUserID} {
				if strings.Contains(stderr.String(), secret) {
					t.Errorf("stderr leaks %q", secret)
				}
			}
		})
	}
}
