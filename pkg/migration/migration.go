package migration

import (
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/lib/pq"
)

// Config holds the migration configuration parameters.
type Config struct {
	MigrationsPath string
	DatabaseURL    string
	Logger         *slog.Logger
}

// Runner handles database schema migrations.
type Runner struct {
	config *Config
	logger *slog.Logger
}

// NewRunner creates and returns an initialized migration Runner.
func NewRunner(config *Config) *Runner {
	logger := config.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stdout, nil))
	}

	return &Runner{
		config: config,
		logger: logger,
	}
}

// Up applies all pending database migrations.
func (r *Runner) Up() error {
	r.logger.Info("Executing pending migrations up...")

	m, err := r.getMigrate()
	if err != nil {
		return fmt.Errorf("failed to initialize migrate: %w", err)
	}
	defer m.Close()

	if err := m.Up(); err != nil {
		if err == migrate.ErrNoChange {
			r.logger.Info("Database schema is already up to date (no change)")
			return nil
		}
		return fmt.Errorf("failed to run migrations up: %w", err)
	}

	r.logger.Info("All pending migrations applied successfully")
	return nil
}

// Down rolls back the last migration step (-1).
func (r *Runner) Down() error {
	r.logger.Info("Rolling back the last migration step...")

	m, err := r.getMigrate()
	if err != nil {
		return fmt.Errorf("failed to initialize migrate: %w", err)
	}
	defer m.Close()

	if err := m.Steps(-1); err != nil {
		if err == migrate.ErrNoChange {
			r.logger.Info("No migrations to roll back")
			return nil
		}
		return fmt.Errorf("failed to roll back migration: %w", err)
	}

	r.logger.Info("Last migration step rolled back successfully")
	return nil
}

// Force sets the database migration version without executing migration files.
func (r *Runner) Force(version int) error {
	r.logger.Warn("Forcing migration version", "target_version", version)

	m, err := r.getMigrate()
	if err != nil {
		return fmt.Errorf("failed to initialize migrate: %w", err)
	}
	defer m.Close()

	if err := m.Force(version); err != nil {
		return fmt.Errorf("failed to force migration version: %w", err)
	}

	r.logger.Info("Migration version forced successfully", "version", version)
	return nil
}

// Drop drops all tables and migration tracking state in the database.
func (r *Runner) Drop() error {
	r.logger.Warn("Dropping all database tables and schema migrations...")

	m, err := r.getMigrate()
	if err != nil {
		return fmt.Errorf("failed to initialize migrate: %w", err)
	}
	defer m.Close()

	if err := m.Drop(); err != nil {
		return fmt.Errorf("failed to drop migrations: %w", err)
	}

	r.logger.Info("Database schema dropped successfully")
	return nil
}

// Version returns the current applied migration version and dirty status.
func (r *Runner) Version() (uint, bool, error) {
	m, err := r.getMigrate()
	if err != nil {
		return 0, false, fmt.Errorf("failed to initialize migrate: %w", err)
	}
	defer m.Close()

	version, dirty, err := m.Version()
	if err != nil {
		if err == migrate.ErrNilVersion {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("failed to get current migration version: %w", err)
	}

	return version, dirty, nil
}

// getMigrate instantiates the golang-migrate driver and source.
func (r *Runner) getMigrate() (*migrate.Migrate, error) {
	db, err := sql.Open("postgres", r.config.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	driver, err := postgres.WithInstance(db, &postgres.Config{})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to create postgres driver instance: %w", err)
	}

	absPath, err := filepath.Abs(r.config.MigrationsPath)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("invalid migrations path %q: %w", r.config.MigrationsPath, err)
	}
	cleanPath := filepath.ToSlash(absPath)

	m, err := migrate.NewWithDatabaseInstance(
		fmt.Sprintf("file://%s", cleanPath),
		"postgres",
		driver,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create migrate instance: %w", err)
	}

	return m, nil
}

// AutoMigrate runs migrations on application startup.
func AutoMigrate(dbURL, migrationsPath string, logger *slog.Logger) error {
	runner := NewRunner(&Config{
		MigrationsPath: migrationsPath,
		DatabaseURL:    dbURL,
		Logger:         logger,
	})

	version, dirty, err := runner.Version()
	if err != nil {
		logger.Error("Failed to check migration version", "error", err)
		return err
	}

	if dirty {
		logger.Error("Database is in dirty migration state. Run 'migrate force' after fixing", "version", version)
		return fmt.Errorf("database in dirty state at version %d", version)
	}

	logger.Info("Current database schema version", "version", version)

	if err := runner.Up(); err != nil {
		return err
	}

	newVersion, _, err := runner.Version()
	if err != nil {
		return err
	}

	logger.Info("Database migrations completed", "previous_version", version, "current_version", newVersion)
	return nil
}
