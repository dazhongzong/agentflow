package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Database struct {
	SQL  *sql.DB
	GORM *gorm.DB
}

func OpenPool(cfg config.Database) (*sql.DB, error) {
	conn, err := pgx.ParseConfig(cfg.URL)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection options in AF_DATABASE_URL")
	}
	conn.ConnectTimeout = cfg.ConnectTimeout
	pool := stdlib.OpenDB(*conn)
	pool.SetMaxOpenConns(cfg.MaxOpenConns)
	pool.SetMaxIdleConns(cfg.MaxIdleConns)
	pool.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	pool.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
	return pool, nil
}

func Open(ctx context.Context, cfg config.Database) (_ *Database, err error) {
	pool, err := OpenPool(cfg)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, Close(pool))
		}
	}()

	probe, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()
	if err := pool.PingContext(probe); err != nil {
		if ctxErr := probe.Err(); ctxErr != nil {
			return nil, fmt.Errorf("Ping PostgreSQL: %w", ctxErr)
		}
		return nil, errors.New("connect to PostgreSQL failed; check database availability and credentials")
	}

	orm, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, errors.New("initialize PostgreSQL GORM adapter failed")
	}
	return &Database{SQL: pool, GORM: orm}, nil
}

func Close(pool *sql.DB) error {
	if err := pool.Close(); err != nil {
		return errors.New("close PostgreSQL connection pool failed")
	}
	return nil
}
