package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Database struct {
	URL             string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration
	ConnectTimeout  time.Duration
	PingTimeout     time.Duration
}

func LoadDatabase() (Database, error) {
	cfg := Database{URL: os.Getenv("AF_DATABASE_URL")}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") ||
		u.Hostname() == "" || strings.TrimPrefix(u.Path, "/") == "" || u.Fragment != "" {
		return Database{}, errors.New("AF_DATABASE_URL must be a PostgreSQL URL with a host and database name")
	}

	cfg.MaxOpenConns, err = envInt("AF_DB_MAX_OPEN_CONNS", 20, 1)
	if err != nil {
		return Database{}, err
	}
	cfg.MaxIdleConns, err = envInt("AF_DB_MAX_IDLE_CONNS", 5, 0)
	if err != nil {
		return Database{}, err
	}
	if cfg.MaxIdleConns > cfg.MaxOpenConns {
		return Database{}, errors.New("AF_DB_MAX_IDLE_CONNS must not exceed AF_DB_MAX_OPEN_CONNS")
	}
	cfg.ConnMaxLifetime, err = envDuration("AF_DB_CONN_MAX_LIFETIME", 30*time.Minute)
	if err != nil {
		return Database{}, err
	}
	cfg.ConnMaxIdleTime, err = envDuration("AF_DB_CONN_MAX_IDLE_TIME", 5*time.Minute)
	if err != nil {
		return Database{}, err
	}
	cfg.ConnectTimeout, err = envDuration("AF_DB_CONNECT_TIMEOUT", 3*time.Second)
	if err != nil {
		return Database{}, err
	}
	cfg.PingTimeout, err = envDuration("AF_DB_PING_TIMEOUT", time.Second)
	if err != nil {
		return Database{}, err
	}
	return cfg, nil
}

func envInt(key string, fallback, min int) (int, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < min {
		return 0, fmt.Errorf("%s must be an integer at least %d", key, min)
	}
	return number, nil
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("%s must be a positive Go duration", key)
	}
	return duration, nil
}
