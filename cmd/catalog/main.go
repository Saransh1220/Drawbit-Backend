package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/drawbit/backend/internal/modules/architecture"
	"github.com/drawbit/backend/internal/modules/architecture/application"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

	var dbURL string
	var dir string
	var strict bool
	flag.StringVar(&dbURL, "db", "", "PostgreSQL database URL (defaults to DATABASE_URL env var)")
	flag.StringVar(&dir, "dir", "catalog/components", "Path to component catalog pack directory")
	flag.BoolVar(&strict, "strict", true, "Fail if an existing published revision hash differs from the pack file")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		printUsage()
		os.Exit(1)
	}

	command := args[0]
	if command == "validate" {
		packs, err := application.ReadPackDir(dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "catalog validation failed: %v\n", err)
			os.Exit(1)
		}
		revs := 0
		for _, p := range packs {
			revs += len(p.Revisions)
		}
		fmt.Printf("validated %d component(s), %d revision(s) in %s\n", len(packs), revs, dir)
		return
	}

	if dbURL == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if dbURL == "" {
		dbURL = "postgres://postgres:postgres@localhost:5433/drawbit?sslmode=disable"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect database: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	mod := architecture.NewModule(pool)
	switch command {
	case "export":
		count, err := mod.Service.ExportPack(ctx, dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "catalog export failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("exported %d component(s) to %s\n", count, dir)
	case "sync":
		summary, err := mod.Service.SyncPack(ctx, dir, strict)
		if err != nil {
			fmt.Fprintf(os.Stderr, "catalog sync failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("synced %d component(s): %d metadata upserts, %d revisions inserted, %d skipped\n",
			summary.Components, summary.MetadataUpserted, summary.RevisionsInserted, summary.RevisionsSkipped)
	default:
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`Drawbit Architecture Component Catalog CLI

Usage:
  go run ./cmd/catalog [flags] <command>

Commands:
  validate   Validate pack JSON files offline (no database required)
  export     Export database components and immutable revisions to Git-tracked JSON files
  sync       Idempotently sync Git-tracked JSON pack into target database

Flags:
  -dir string    Catalog pack directory (default "catalog/components")
  -db string     Database URL (defaults to DATABASE_URL in .env)
  -strict        Fail if any existing DB revision hash differs from pack file (default true)`)
}
