// Package config loads the bot configuration from the environment.
package config

import "github.com/caarlos0/env/v11"

// Config holds the bot configuration.
type Config struct {
	AnthropicAPIKey  string  `env:"ANTHROPIC_API_KEY,required,notEmpty"`
	AnthropicModel   string  `env:"ANTHROPIC_MODEL" envDefault:"claude-haiku-5-5"`
	TelegramBotToken string  `env:"TELEGRAM_BOT_TOKEN,required,notEmpty"`
	AllowedUserIDs   []int64 `env:"TELEGRAM_ALLOWED_USER_IDS,required,notEmpty"`
}

// Load reads the configuration from environ.
func Load(environ map[string]string) (Config, error) {
	return env.ParseAsWithOptions[Config](env.Options{Environment: environ})
}
