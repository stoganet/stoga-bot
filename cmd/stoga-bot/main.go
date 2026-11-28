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
	"syscall"

	"github.com/caarlos0/env/v11"
	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/config"
	"github.com/stoganet/stoga-bot/internal/matrix"
)

var version = "dev"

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

	log := zerolog.New(stderr).Level(zerolog.InfoLevel).With().Timestamp().Logger()
	log.Info().Str("version", version).Stringer("user_id", cfg.UserID).Msg("starting")
	defer log.Info().Msg("shutting down")

	client, err := matrix.Open(ctx, matrix.Config{
		HomeserverURL: cfg.HomeserverURL,
		UserID:        cfg.UserID,
		Password:      cfg.Password,
		PickleKey:     cfg.PickleKey,
		DBPath:        filepath.Join(cfg.DataDir, "stoga-bot.db"),
	}, logHandler{log: log}, log)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open matrix: %w", err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			log.Error().Err(err).Msg("failed to close matrix")
		}
	}()

	if err := client.Run(ctx); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	return nil
}

type logHandler struct {
	log zerolog.Logger
}

func (h logHandler) HandleInvite(_ context.Context, inv matrix.Invite) {
	h.log.Info().Stringer("room_id", inv.RoomID).Stringer("inviter", inv.Inviter).Msg("invite received")
}

func (h logHandler) HandleMessage(_ context.Context, msg matrix.Message) {
	h.log.Info().Stringer("room_id", msg.RoomID).Stringer("event_id", msg.EventID).Stringer("sender", msg.Sender).Msg("message received")
}
