package main

import (
	"context"
	"flag"
	"fmt"
	"net/mail"
	"os"
	"strings"

	authInfra "github.com/drawbit/backend/internal/modules/auth/infrastructure"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

	var dbURL string
	var email string
	flag.StringVar(&dbURL, "db", "", "PostgreSQL database URL (defaults to DATABASE_URL env var)")
	flag.StringVar(&email, "email", "", "Account email address for grant/revoke")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		printUsage()
		os.Exit(1)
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

	repo := authInfra.NewPostgresUserRepository(pool)
	switch args[0] {
	case "grant", "revoke":
		normalized := strings.ToLower(strings.TrimSpace(email))
		parsed, err := mail.ParseAddress(normalized)
		if err != nil || strings.ToLower(parsed.Address) != normalized {
			fmt.Fprintln(os.Stderr, "valid -email is required")
			os.Exit(1)
		}
		target := args[0] == "grant"
		found, isAnon, err := repo.SetAdminByEmail(ctx, normalized, target)
		if err != nil {
			fmt.Fprintf(os.Stderr, "update admin entitlement: %v\n", err)
			os.Exit(1)
		}
		if !found {
			fmt.Fprintf(os.Stderr, "no account found for %s\n", normalized)
			os.Exit(1)
		}
		if isAnon {
			fmt.Fprintf(os.Stderr, "refusing to modify anonymous account %s\n", normalized)
			os.Exit(1)
		}
		fmt.Printf("admin=%v updated for %s\n", target, normalized)
	case "list":
		admins, err := repo.ListAdmins(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "list admins: %v\n", err)
			os.Exit(1)
		}
		for _, u := range admins {
			addr := "<no-email>"
			if u.Email != nil && *u.Email != "" {
				addr = *u.Email
			}
			fmt.Printf("%s\t%s\n", u.ID, addr)
		}
	default:
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`Drawbit Admin Entitlement CLI

Usage:
  go run ./cmd/admin [flags] <command>

Commands:
  grant     Grant is_admin to an existing non-anonymous account (requires -email)
  revoke    Revoke is_admin from an existing non-anonymous account (requires -email)
  list      List all non-anonymous admin accounts

Flags:
  -db string      Database URL (defaults to DATABASE_URL in .env)
  -email string   Target account email address`)
}
