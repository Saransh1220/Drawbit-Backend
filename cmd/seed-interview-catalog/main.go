package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	aiInfra "github.com/drawbit/backend/internal/modules/ai/infrastructure"
	"github.com/drawbit/backend/internal/modules/interview/content"
	"github.com/drawbit/backend/internal/modules/interview/infrastructure"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

	var databaseURL string
	flag.StringVar(&databaseURL, "db", "", "PostgreSQL database URL (defaults to DATABASE_URL env var)")
	flag.Parse()

	if databaseURL == "" {
		databaseURL = os.Getenv("DATABASE_URL")
	}
	if databaseURL == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL (or -db flag) is required")
		os.Exit(1)
	}

	cat, err := content.LoadEmbedded()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load embedded interview catalog: %v\n", err)
		os.Exit(1)
	}
	policies, err := content.LoadPolicies(cat)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load embedded interview policies: %v\n", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect database: %v\n", err)
		os.Exit(1)
	}
	defer pool.Close()

	store := infrastructure.NewPostgresStore(pool, aiInfra.NewPostgresStore(pool, nil))
	now := time.Now().UTC()
	manifests := cat.All()
	if err := store.SeedCatalog(ctx, manifests, now); err != nil {
		fmt.Fprintf(os.Stderr, "seed interview catalog: %v\n", err)
		os.Exit(1)
	}
	if err := store.SeedPolicies(ctx, policies.Levels, policies.StageCriteria, now); err != nil {
		fmt.Fprintf(os.Stderr, "seed interview policies: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Seeded %d interview question manifest(s) and %d level policy(s).\n", len(manifests), len(policies.Levels))
}
