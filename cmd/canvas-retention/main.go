package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/drawbit/backend/internal/modules/canvas/infrastructure"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Getenv("DRAWBIT_RETENTION_DATABASE_URL"), os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, databaseURL string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("canvas-retention", flag.ContinueOnError)
	flags.SetOutput(stderr)
	scopeFlag := flags.String("scope", "", "retention scope: history or trash")
	confirmation := flags.String("confirm", "", "apply the batch with this preview confirmation")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	scope := infrastructure.RetentionScope(*scopeFlag)
	if flags.NArg() != 0 || (scope != infrastructure.RetainHistory && scope != infrastructure.RetainTrash) {
		return errors.New("specify -scope history or -scope trash")
	}
	confirmProvided := false
	flags.Visit(func(f *flag.Flag) { confirmProvided = confirmProvided || f.Name == "confirm" })
	if confirmProvided {
		if _, err := hex.DecodeString(*confirmation); err != nil || len(*confirmation) != 64 {
			return errors.New("-confirm requires the 64-character confirmation from a preview")
		}
	}
	if databaseURL == "" {
		return errors.New("set DRAWBIT_RETENTION_DATABASE_URL to the intended database")
	}
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return errors.New("could not configure the retention database connection")
	}
	defer pool.Close()
	report, err := infrastructure.NewRepository(pool).RunRetention(ctx, scope, *confirmation)
	if err != nil {
		return safeRetentionError(err)
	}
	return json.NewEncoder(out).Encode(report)
}

func safeRetentionError(err error) error {
	if errors.Is(err, infrastructure.ErrRetentionPreviewChanged) {
		return err
	}
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) {
		if dbErr.Code == "55P03" {
			return errors.New("a canvas is busy; run a new preview and retry")
		}
		return fmt.Errorf("retention transaction failed (SQLSTATE %s)", dbErr.Code)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("retention command timed out; run a new preview before retrying")
	}
	return errors.New("retention command failed; check the database connection and run a new preview")
}
