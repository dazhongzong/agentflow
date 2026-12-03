package redis

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/dazhongzong/agentflow/internal/config"
	goredis "github.com/redis/go-redis/v9"
)

type Client struct {
	Redis *goredis.Client
}

// Open verifies Redis and transfers ownership of the client to the caller on success.
func Open(ctx context.Context, cfg config.Redis) (*Client, error) {
	client := &Client{Redis: goredis.NewClient(&goredis.Options{
		Addr:                  cfg.Addr,
		Password:              cfg.Password,
		Protocol:              2,
		DB:                    0,
		PoolSize:              cfg.PoolSize,
		MaxActiveConns:        cfg.MaxActiveConns,
		MinIdleConns:          0,
		MaxIdleConns:          cfg.MaxIdleConns,
		ConnMaxIdleTime:       5 * time.Minute,
		ConnMaxLifetime:       30 * time.Minute,
		DialTimeout:           cfg.DialTimeout,
		ReadTimeout:           cfg.ReadTimeout,
		WriteTimeout:          cfg.WriteTimeout,
		PoolTimeout:           cfg.PoolTimeout,
		DialerRetries:         1,
		MaxRetries:            -1,
		ContextTimeoutEnabled: true,
		PipelinePoolSize:      -1,
	})}
	probe, cancel := context.WithTimeout(ctx, cfg.PingTimeout)
	defer cancel()
	if err := client.PingContext(probe); err != nil {
		return nil, errors.Join(fmt.Errorf("initialize Redis: %w", err), client.Close())
	}
	return client, nil
}

func (c *Client) PingContext(ctx context.Context) error {
	if err := c.Redis.Ping(ctx).Err(); err != nil {
		switch {
		case ctx.Err() != nil:
			return fmt.Errorf("ping Redis: %w", ctx.Err())
		case errors.Is(err, context.Canceled):
			return fmt.Errorf("ping Redis: %w", context.Canceled)
		case errors.Is(err, context.DeadlineExceeded):
			return fmt.Errorf("ping Redis: %w", context.DeadlineExceeded)
		}
		var networkErr net.Error
		if errors.As(err, &networkErr) && networkErr.Timeout() {
			return errors.New("Redis ping timed out")
		}
		return errors.New("ping Redis failed; check availability and credentials")
	}
	return nil
}

func (c *Client) Close() error {
	if err := c.Redis.Close(); err != nil {
		return errors.New("close Redis client failed")
	}
	return nil
}
