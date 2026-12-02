package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) (err error) {
	flags := flag.NewFlagSet("agentflow-migrate", flag.ContinueOnError)
	dir := flags.String("dir", "migrations", "directory containing versioned SQL files")
	if err := flags.Parse(args); err != nil {
		return err
	}
	operation := flags.Arg(0)
	if flags.NArg() != 1 || (operation != "up" && operation != "down" && operation != "version") {
		return errors.New("usage: agentflow-migrate [-dir path] up|down|version")
	}
	cfg, err := config.LoadDatabase()
	if err != nil {
		return err
	}

	source, err := iofs.New(os.DirFS(*dir), ".")
	if err != nil {
		return fmt.Errorf("read SQL migrations: %w", err)
	}
	_, firstErr := source.First()
	empty := errors.Is(firstErr, fs.ErrNotExist)
	if firstErr != nil && !empty {
		return fmt.Errorf("discover SQL migrations: %w", firstErr)
	}

	pool, err := db.OpenPool(cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close(pool)) }()
	ctx, cancel := context.WithTimeout(context.Background(), cfg.ConnectTimeout)
	defer cancel()
	conn, err := pool.Conn(ctx)
	if err != nil {
		return errors.New("connect to PostgreSQL for migrations failed")
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, sql.ErrConnDone) {
			err = errors.Join(err, errors.New("release migration connection failed"))
		}
	}()
	if _, err := conn.ExecContext(ctx,
		"SELECT set_config('statement_timeout', $1, false), set_config('lock_timeout', $2, false)",
		"30s", "5s"); err != nil {
		return errors.New("set PostgreSQL migration timeouts failed")
	}
	driver, err := postgres.WithConnection(ctx, conn, &postgres.Config{StatementTimeout: 30 * time.Second})
	if err != nil {
		return errors.New("initialize PostgreSQL migration driver failed")
	}
	runner, err := migrate.NewWithInstance("sql", source, "postgres", driver)
	if err != nil {
		return errors.New("initialize migration runner failed")
	}
	defer func() {
		sourceErr, databaseErr := runner.Close()
		if sourceErr != nil || databaseErr != nil {
			err = errors.Join(err, errors.New("close migration runner failed"))
		}
	}()
	runner.LockTimeout = 5 * time.Second
	version, dirty, err := driver.Version()
	if err != nil {
		return errors.New("read PostgreSQL migration version failed")
	}
	if dirty {
		return dirtyMigration(version)
	}
	if operation == "version" {
		if version == database.NilVersion {
			fmt.Println("no migration version")
		} else {
			fmt.Println("migration version", version)
		}
		return nil
	}

	if empty {
		if version != database.NilVersion {
			return errors.New("SQL migration directory is empty for a database with an applied version")
		}
		fmt.Println("no SQL migrations")
		return nil
	}

	message := "migrations applied"
	if operation == "down" {
		if version == database.NilVersion {
			fmt.Println("no migration to roll back")
			return nil
		}
		downSQL, _, readErr := source.ReadDown(uint(version))
		if readErr != nil {
			return fmt.Errorf("read down SQL for migration version %d: %w", version, readErr)
		}
		if closeErr := downSQL.Close(); closeErr != nil {
			return fmt.Errorf("close down SQL for migration version %d: %w", version, closeErr)
		}
		err = runner.Steps(-1)
		message = "migration rolled back"
	} else {
		err = runner.Up()
	}
	switch {
	case err == nil:
		fmt.Println(message)
	case errors.Is(err, migrate.ErrNoChange):
		fmt.Println("no pending migrations")
	default:
		if version, dirty, versionErr := driver.Version(); versionErr == nil && dirty {
			return dirtyMigration(version)
		}
		return fmt.Errorf("PostgreSQL %s migration failed", operation)
	}
	return nil
}

func dirtyMigration(version int) error {
	return fmt.Errorf("migration version %d is dirty; inspect migration SQL and database state", version)
}
