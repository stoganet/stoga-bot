package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/access"
	"github.com/stoganet/stoga-bot/internal/agent"
	"github.com/stoganet/stoga-bot/internal/claude"
	"github.com/stoganet/stoga-bot/internal/config"
	"github.com/stoganet/stoga-bot/internal/database"
	"github.com/stoganet/stoga-bot/internal/github"
	"github.com/stoganet/stoga-bot/internal/handler"
	"github.com/stoganet/stoga-bot/internal/logs"
	"github.com/stoganet/stoga-bot/internal/matrix"
	"github.com/stoganet/stoga-bot/internal/sqlstore"
)

var version = "dev"

const agentTimeout = 10 * time.Minute

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	err := run(ctx, os.Args[1:], env.ToMap(os.Environ()), os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "stoga-bot:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, environ map[string]string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stoga-bot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parse flags: %w", err)
	}
	if *showVersion {
		_, err := fmt.Fprintf(stdout, "stoga-bot %s\n", version)
		return err
	}

	cfg, err := config.Load(environ)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	roomTools := map[string][]agent.Tool{}
	if cfg.GitHub() {
		gitHub, err := github.New(int64(cfg.GitHubAppID), pemKey(cfg.GitHubAppKey), cfg.GitHubOwner, "", cfg.GitHubTrustedBots)
		if err != nil {
			return fmt.Errorf("github: %w", err)
		}
		for _, r := range cfg.GitHubReadRooms {
			roomTools[r.String()] = append(roomTools[r.String()], gitHub.ReadTools()...)
		}
		for _, r := range cfg.GitHubWriteRooms {
			roomTools[r.String()] = append(roomTools[r.String()], gitHub.WriteTools()...)
		}
	}
	if cfg.Logs() {
		logsClient, err := logs.New(cfg.LogsURL, cfg.LogsUser, cfg.LogsPassword)
		if err != nil {
			return fmt.Errorf("logs: %w", err)
		}
		for _, r := range cfg.LogsRooms {
			roomTools[r.String()] = append(roomTools[r.String()], logsClient.Tools(time.Now, time.Local)...)
		}
	}

	log := zerolog.New(stderr).Level(zerolog.InfoLevel).With().Timestamp().Logger()
	log.Info().Str("version", version).Stringer("user_id", cfg.UserID).Bool("github", cfg.GitHub()).Bool("logs", cfg.Logs()).Msg("starting")
	defer log.Info().Msg("shutting down")

	db, err := database.Open(ctx, filepath.Join(cfg.DataDir, "stoga-bot.db"))
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Error().Err(err).Msg("failed to close database")
		}
	}()

	store, err := sqlstore.Open(ctx, db, log)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("history store: %w", err)
	}
	a := agent.New(claude.New(cfg.AnthropicAPIKey), store, agentTimeout, roomTools)

	client, err := matrix.Open(ctx, matrix.Config{
		HomeserverURL:      cfg.HomeserverURL,
		UserID:             cfg.UserID,
		Password:           cfg.Password,
		PickleKey:          cfg.PickleKey,
		RecoveryPassphrase: cfg.RecoveryPassphrase,
	}, db, handler.New(access.New(cfg.AdminUserID), time.Now(), a, log), log)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open matrix: %w", err)
	}

	if err := client.Run(ctx); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	return nil
}

// pemKey accepts a PEM key whose newlines are written as \n, because env files cannot hold multi-line values.
func pemKey(s string) []byte {
	return []byte(strings.ReplaceAll(s, `\n`, "\n"))
}
