package config

import (
	"errors"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

type Redis struct {
	Addr           string
	Password       string
	PoolSize       int
	MaxActiveConns int
	MaxIdleConns   int
	DialTimeout    time.Duration
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
	PoolTimeout    time.Duration
	PingTimeout    time.Duration
}

func LoadRedis() (Redis, error) {
	addr := os.Getenv("AF_REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:6379"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || strings.ContainsAny(host, " \t\r\n/@?#") {
		return Redis{}, errors.New("AF_REDIS_ADDR must be in host:port format")
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return Redis{}, errors.New("AF_REDIS_ADDR port must be between 1 and 65535")
	}
	cfg := Redis{
		Addr:     net.JoinHostPort(host, strconv.FormatUint(number, 10)),
		Password: os.Getenv("AF_REDIS_PASSWORD"),
	}
	if cfg.Password == "" {
		return Redis{}, errors.New("AF_REDIS_PASSWORD is required")
	}

	cfg.PoolSize, err = envInt("AF_REDIS_POOL_SIZE", 20, 1)
	if err != nil {
		return Redis{}, err
	}
	cfg.MaxActiveConns, err = envInt("AF_REDIS_MAX_ACTIVE_CONNS", 20, 1)
	if err != nil {
		return Redis{}, err
	}
	if cfg.MaxActiveConns > math.MaxInt32 {
		return Redis{}, errors.New("AF_REDIS_MAX_ACTIVE_CONNS exceeds the Redis pool limit")
	}
	if cfg.PoolSize > cfg.MaxActiveConns {
		return Redis{}, errors.New("AF_REDIS_POOL_SIZE must not exceed AF_REDIS_MAX_ACTIVE_CONNS")
	}
	cfg.MaxIdleConns, err = envInt("AF_REDIS_MAX_IDLE_CONNS", 5, 1)
	if err != nil {
		return Redis{}, err
	}
	if cfg.MaxIdleConns > cfg.PoolSize {
		return Redis{}, errors.New("AF_REDIS_MAX_IDLE_CONNS must not exceed AF_REDIS_POOL_SIZE")
	}

	cfg.DialTimeout, err = envDuration("AF_REDIS_DIAL_TIMEOUT", 2*time.Second)
	if err != nil {
		return Redis{}, err
	}
	cfg.ReadTimeout, err = envDuration("AF_REDIS_READ_TIMEOUT", time.Second)
	if err != nil {
		return Redis{}, err
	}
	cfg.WriteTimeout, err = envDuration("AF_REDIS_WRITE_TIMEOUT", time.Second)
	if err != nil {
		return Redis{}, err
	}
	cfg.PoolTimeout, err = envDuration("AF_REDIS_POOL_TIMEOUT", time.Second)
	if err != nil {
		return Redis{}, err
	}
	cfg.PingTimeout, err = envDuration("AF_REDIS_PING_TIMEOUT", time.Second)
	if err != nil {
		return Redis{}, err
	}
	return cfg, nil
}
