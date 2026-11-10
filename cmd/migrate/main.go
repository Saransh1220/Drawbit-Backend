package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strconv"

	"github.com/drawbit/backend/pkg/migration"
	"github.com/joho/godotenv"
)

func main() {
	// Attempt to load .env from current directory or project root
	_ = godotenv.Load()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	var migrationsPath string
	var databaseURL string

	flag.StringVar(&migrationsPath, "path", "db/migrations", "Path to migrations folder")
	flag.StringVar(&databaseURL, "db", "", "PostgreSQL database URL (defaults to DATABASE_URL env var)")
	flag.Parse()

	if databaseURL == "" {
		databaseURL = os.Getenv("DATABASE_URL")
	}
	if databaseURL == "" {
		databaseURL = "postgres://postgres:postgres@localhost:5433/drawbit?sslmode=disable"
	}

	args := flag.Args()
	if len(args) == 0 {
		printUsage()
		os.Exit(1)
	}

	command := args[0]
	runner := migration.NewRunner(&migration.Config{
		MigrationsPath: migrationsPath,
		DatabaseURL:    databaseURL,
		Logger:         logger,
	})

	switch command {
	case "up":
		if err := runner.Up(); err != nil {
			logger.Error("Migration up failed", "error", err)
			os.Exit(1)
		}
	case "down":
		if err := runner.Down(); err != nil {
			logger.Error("Migration down failed", "error", err)
			os.Exit(1)
		}
	case "version":
		version, dirty, err := runner.Version()
		if err != nil {
			logger.Error("Failed to get migration version", "error", err)
			os.Exit(1)
		}
		fmt.Printf("Current migration version: %d (dirty: %v)\n", version, dirty)
	case "force":
		if len(args) < 2 {
			logger.Error("Version argument required for force command (e.g. 'migrate force 1')")
			os.Exit(1)
		}
		v, err := strconv.Atoi(args[1])
		if err != nil {
			logger.Error("Invalid version number", "version", args[1], "error", err)
			os.Exit(1)
		}
		if err := runner.Force(v); err != nil {
			logger.Error("Force migration version failed", "error", err)
			os.Exit(1)
		}
	case "drop":
		if err := runner.Drop(); err != nil {
			logger.Error("Drop migrations failed", "error", err)
			os.Exit(1)
		}
	default:
		logger.Error("Unknown migration command", "command", command)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`Drawbit Database Migration CLI

Usage:
  go run ./cmd/migrate [flags] <command> [arguments]

Commands:
  up                Apply all pending migrations
  down              Rollback the most recent migration step
  version           Show the current schema version and dirty flag
  force <version>   Force set migration version (recovers from dirty state)
  drop              Drop all tables and schema migrations (WARNING: destructive)

Flags:
  -path string      Path to migrations directory (default "db/migrations")
  -db string        Database URL (defaults to DATABASE_URL in .env)`)
}
