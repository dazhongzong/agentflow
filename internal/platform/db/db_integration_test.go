//go:build integration

package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dazhongzong/agentflow/internal/config"
)

func TestPostgreSQLPool(t *testing.T) {
	cfg, err := config.LoadDatabase()
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxOpenConns, cfg.MaxIdleConns = 2, 1
	cfg.ConnMaxIdleTime = 150 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	database, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Close(database.SQL); err != nil {
			t.Error(err)
		}
	})

	pool := database.SQL
	gormPool, err := database.GORM.DB()
	if err != nil || gormPool != pool {
		t.Fatal("GORM must share the API database/sql pool")
	}
	if pool.Stats().MaxOpenConnections != 2 {
		t.Fatalf("wrong pool limit: %+v", pool.Stats())
	}
	first, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	wait, endWait := context.WithTimeout(ctx, 150*time.Millisecond)
	extra, err := pool.Conn(wait)
	endWait()
	if extra != nil {
		extra.Close()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a bounded wait for a pool connection, got %v", err)
	}
	if stats := pool.Stats(); stats.OpenConnections != 2 || stats.InUse != 2 || stats.WaitCount == 0 {
		t.Fatalf("unexpected saturated pool stats: %+v", stats)
	}

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if stats := pool.Stats(); stats.InUse != 0 || stats.Idle != 1 || stats.OpenConnections != 1 {
		t.Fatalf("connections were not returned within the idle limit: %+v", stats)
	}

	query, cancelQuery := context.WithTimeout(ctx, 150*time.Millisecond)
	_, err = pool.ExecContext(query, "SELECT pg_sleep(5)")
	cancelQuery()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the database query to be canceled, got %v", err)
	}
	var value int
	if err := database.GORM.WithContext(ctx).Raw("SELECT 1").Scan(&value).Error; err != nil || value != 1 {
		t.Fatalf("GORM query after cancellation: value=%d, err=%v", value, err)
	}

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if stats := pool.Stats(); stats.MaxIdleTimeClosed > 0 && stats.Idle == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("idle connection did not expire: %+v", pool.Stats())
		case <-ticker.C:
		}
	}
}
