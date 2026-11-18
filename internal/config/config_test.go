package config

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

const (
	sentinelAPIKey   = "sk-ant-SENTINEL"
	sentinelBotToken = "123456:SENTINEL"
)

var validEnv = map[string]string{
	"ANTHROPIC_API_KEY":         sentinelAPIKey,
	"TELEGRAM_BOT_TOKEN":        sentinelBotToken,
	"TELEGRAM_ALLOWED_USER_IDS": "1001,2002",
}

func TestLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr string
	}{
		{
			name: "defaults model",
			env:  validEnv,
			want: Config{
				AnthropicAPIKey:  sentinelAPIKey,
				AnthropicModel:   "claude-haiku-5-5",
				TelegramBotToken: sentinelBotToken,
				AllowedUserIDs:   []int64{1001, 2002},
			},
		},
		{
			name: "overrides model",
			env:  with("ANTHROPIC_MODEL", "claude-sonnet-5-5"),
			want: Config{
				AnthropicAPIKey:  sentinelAPIKey,
				AnthropicModel:   "claude-sonnet-5-5",
				TelegramBotToken: sentinelBotToken,
				AllowedUserIDs:   []int64{1001, 2002},
			},
		},
		{name: "missing api key", env: without("ANTHROPIC_API_KEY"), wantErr: "ANTHROPIC_API_KEY"},
		{name: "empty api key", env: with("ANTHROPIC_API_KEY", ""), wantErr: "ANTHROPIC_API_KEY"},
		{name: "missing bot token", env: without("TELEGRAM_BOT_TOKEN"), wantErr: "TELEGRAM_BOT_TOKEN"},
		{name: "missing user IDs", env: without("TELEGRAM_ALLOWED_USER_IDS"), wantErr: "TELEGRAM_ALLOWED_USER_IDS"},
		{name: "non-numeric user ID", env: with("TELEGRAM_ALLOWED_USER_IDS", "1001,abc"), wantErr: "AllowedUserIDs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Load(tt.env)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %v, want it to contain %q", err, tt.wantErr)
				}
				for _, secret := range []string{sentinelAPIKey, sentinelBotToken} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("Load() error leaks %q", secret)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got.AnthropicAPIKey != tt.want.AnthropicAPIKey ||
				got.AnthropicModel != tt.want.AnthropicModel ||
				got.TelegramBotToken != tt.want.TelegramBotToken ||
				!slices.Equal(got.AllowedUserIDs, tt.want.AllowedUserIDs) {
				t.Errorf("Load() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func with(key, value string) map[string]string {
	env := maps.Clone(validEnv)
	env[key] = value
	return env
}

func without(key string) map[string]string {
	env := maps.Clone(validEnv)
	delete(env, key)
	return env
}
