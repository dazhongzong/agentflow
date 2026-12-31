package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/governance"
	"github.com/dazhongzong/agentflow/internal/httpapi"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/dazhongzong/agentflow/internal/platform/redis"
	"github.com/dazhongzong/agentflow/internal/quota"
	"github.com/dazhongzong/agentflow/internal/qwen"
	"github.com/dazhongzong/agentflow/internal/routing"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	gin.SetMode(gin.ReleaseMode)
	// Surface sanitized dependency errors through the application's logger.
	goredis.SetLogger(redisDiagnostics{logger: logger})
	if err := run(logger); err != nil {
		logger.Error("http server failed", "error", err)
		os.Exit(1)
	}
}

type redisDiagnostics struct {
	logger *slog.Logger
}

func (d redisDiagnostics) Printf(ctx context.Context, _ string, _ ...any) {
	d.logger.DebugContext(ctx, "redis driver diagnostic")
}

type member struct {
	id     string
	weight int
}

func configuredMembers(raw string) ([]member, error) {
	var out []member
	seen := map[string]bool{}
	valid := regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,47}$")
	for _, entry := range strings.Split(raw, ",") {
		id, value, _ := strings.Cut(entry, "=")
		weight, err := strconv.Atoi(value)
		if err != nil || weight < 1 || weight > 1000 || len(out) >= 16 || !valid.MatchString(id) || seen[id] {
			return nil, errors.New("invalid pool members")
		}
		seen[id] = true
		out = append(out, member{id, weight})
	}
	return out, nil
}

func run(logger *slog.Logger) (err error) {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	grants := make(map[string][]string)
	if value := strings.TrimSpace(os.Getenv("AF_MOCK_TENANTS")); value != "" {
		for _, tenant := range strings.Split(value, ",") {
			tenant = strings.ToLower(strings.TrimSpace(tenant))
			if !auth.ValidID(tenant) {
				return errors.New("AF_MOCK_TENANTS must contain comma-separated tenant UUIDs")
			}
			grants[tenant] = []string{model.MockID}
		}
	}
	strategy := routing.Weighted
	if value := os.Getenv("AF_MOCK_ROUTING"); value != "" {
		strategy = routing.Strategy(value)
	}
	mock := model.Mock{}
	probeMock := func(ctx context.Context) error { return ctx.Err() }
	multi := os.Getenv("AF_GOVERNANCE") == "pools"
	managed := os.Getenv("AF_BUSINESS_CONFIG")
	if managed != "" && managed != "1" || managed == "1" && (!multi || os.Getenv("AF_WEB") != "1") {
		return errors.New("AF_BUSINESS_CONFIG=1 requires AF_WEB=1 and AF_GOVERNANCE=pools")
	}
	mockEndpoints := []routing.Endpoint{
		{ID: "mock-a", Weight: 2, Capacity: cfg.Traffic.MockEndpointCapacity, Provider: mock, Probe: probeMock},
		{ID: "mock-b", Weight: 1, Capacity: cfg.Traffic.MockEndpointCapacity, Provider: mock, Probe: probeMock},
	}
	if multi && os.Getenv("AF_MOCK_MEMBERS") != "" {
		specs, err := configuredMembers(os.Getenv("AF_MOCK_MEMBERS"))
		if err != nil {
			return err
		}
		mockEndpoints = nil
		for _, m := range specs {
			mockEndpoints = append(mockEndpoints, routing.Endpoint{ID: m.id, Weight: m.weight, Capacity: cfg.Traffic.MockEndpointCapacity, Provider: mock, Probe: probeMock})
		}
	}
	endpoints, err := routing.New(mockEndpoints, strategy, logger)
	if err != nil {
		return fmt.Errorf("initialize Mock routing: %w", err)
	}
	bindings := map[string]model.Binding{model.MockID: {Upstream: "mock-local", Provider: endpoints}}
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pools := map[string]*routing.Pool{model.MockID: endpoints}
	var probes []httpapi.Probe
	for _, spec := range []struct{ id, prefix string }{{model.QwenID, "AF_QWEN"}, {model.Qwen17ID, "AF_QWEN17"}, {model.Qwen4ID, "AF_QWEN4"}} {
		tenants := os.Getenv(spec.prefix + "_TENANTS")
		if tenants == "" && !(managed == "1" && os.Getenv(spec.prefix+"_DIR") != "") {
			continue
		}
		p, err := qwen.New(os.Getenv("AF_QWEN_PYTHON"), os.Getenv(spec.prefix+"_DIR"))
		if err != nil {
			return err
		}
		if os.Getenv("AF_QWEN_DEVICE") == "cuda" {
			p.UseCUDA()
		}
		binding := model.Binding{Upstream: spec.id, Provider: p}
		if multi {
			raw := os.Getenv(spec.prefix + "_MEMBERS")
			if raw == "" {
				raw = spec.id + "-1=1"
			}
			specs, err := configuredMembers(raw)
			if err != nil {
				return err
			}
			var workers []routing.Endpoint
			start := p.Manage
			if managed == "1" {
				start = p.ManageWarm
			}
			for _, m := range specs {
				w, err := start(signals, spec.id, logger)
				if err != nil {
					return fmt.Errorf("start %s/%s: %w", spec.id, m.id, err)
				}
				defer w.Close()
				probes = append(probes, httpapi.Probe{Timeout: time.Second, Pinger: w})
				workers = append(workers, routing.Endpoint{ID: m.id, Weight: m.weight, Capacity: 1, Provider: w, Probe: w.PingContext})
			}
			pool, err := routing.New(workers, routing.Weighted, logger)
			if err != nil {
				return err
			}
			pools[spec.id] = pool
			binding.Provider = pool
		} else if os.Getenv("AF_QWEN_RESIDENT") == "1" {
			w, err := p.Manage(signals, spec.id, logger)
			if err != nil {
				return fmt.Errorf("start %s: %w", spec.id, err)
			}
			defer w.Close()
			probes = append(probes, httpapi.Probe{Timeout: time.Second, Pinger: w})
			binding.Provider = w
		}
		bindings[spec.id] = binding
		if tenants == "" {
			continue
		}
		for _, id := range strings.Split(tenants, ",") {
			id = strings.ToLower(strings.TrimSpace(id))
			if !auth.ValidID(id) {
				return fmt.Errorf("invalid %s_TENANTS", spec.prefix)
			}
			grants[id] = append(grants[id], spec.id)
		}
	}
	models := model.NewRegistry(bindings, grants)
	database, err := db.Open(signals, cfg.Database)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close(database.SQL)) }()

	redisClient, err := redis.Open(signals, cfg.Redis)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, redisClient.Close()) }()
	limiter, err := quota.New(redisClient.Redis, quota.Limits{
		RPM: cfg.Traffic.RPM, TPM: cfg.Traffic.TPM, Inflight: cfg.Traffic.Inflight, GlobalInflight: cfg.Traffic.GlobalInflight,
	})
	if err != nil {
		return err
	}

	listener, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTPAddr, err)
	}

	var ready atomic.Bool
	metrics := httpapi.NewMetrics(database.SQL)
	metrics.TrackPool(endpoints)
	for id, binding := range bindings {
		if worker, ok := binding.Provider.(interface{ Status() (string, int) }); ok {
			metrics.TrackWorker(id, worker.Status)
		}
	}
	access, flush := metrics.AccessLogger(os.Stdout)
	defer flush()
	probes = append(probes,
		httpapi.Probe{Timeout: cfg.Database.PingTimeout, Pinger: database.SQL},
		httpapi.Probe{Timeout: cfg.Redis.PingTimeout, Pinger: redisClient},
	)
	router := httpapi.NewObservedRouter(access, &ready, metrics, probes...)
	if err := metrics.RegisterScrape(router, os.Getenv("AF_METRICS_TOKEN")); err != nil {
		return errors.Join(err, listener.Close())
	}
	var extensions []httpapi.WebExtension
	switch os.Getenv("AF_GOVERNANCE") {
	case "":
	case "pools":
		controls := map[string]*governance.Service{}
		metrics.ByModel = make(map[string]httpapi.RecordFunc)
		worker, stopWorker := context.WithCancel(signals)
		var wg sync.WaitGroup
		defer func() { stopWorker(); wg.Wait() }()
		for id, p := range pools {
			name := id
			if id == model.MockID {
				name = "pool.mock"
			}
			ctx, cancel := context.WithTimeout(signals, 3*time.Second)
			control, err := governance.OpenPool(ctx, database.SQL, name, p, model.IsQwen(id))
			cancel()
			if err != nil {
				return errors.Join(err, listener.Close())
			}
			controls[name] = control
			metrics.ByModel[id] = control.Record
			wg.Go(func() { control.Run(worker) })
			if id != model.MockID {
				wg.Go(func() { p.Probe(worker) })
			}
		}
		governance.RegisterPools(router, controls)
		if managed == "1" {
			ctx, cancel := context.WithTimeout(signals, 10*time.Second)
			business, e := governance.OpenBusiness(ctx, database.SQL, models, bindings, controls, model.Allowance{RPM: cfg.Traffic.RPM, TPM: cfg.Traffic.TPM, Inflight: cfg.Traffic.Inflight}, grants)
			cancel()
			if e != nil {
				return errors.Join(fmt.Errorf("business configuration: %w", e), listener.Close())
			}
			extensions = append(extensions, businessRoutes(database.GORM, business))
			wg.Go(func() { business.Run(worker) })
		}
	case "single-mock":
		pool, openErr := db.OpenPool(cfg.Database)
		if openErr != nil {
			return errors.Join(openErr, listener.Close())
		}
		pool.SetMaxOpenConns(2)
		pool.SetMaxIdleConns(1)
		defer pool.Close()
		control := &governance.Service{DB: pool, Pool: endpoints}
		ctx, cancel := context.WithTimeout(signals, 3*time.Second)
		loadErr := control.Sync(ctx)
		cancel()
		if loadErr != nil {
			return errors.Join(loadErr, listener.Close())
		}
		control.Register(router)
		metrics.OnChat = control.Record
		worker, stopWorker := context.WithCancel(signals)
		done := make(chan struct{})
		go func() { defer close(done); control.Run(worker) }()
		defer func() { stopWorker(); <-done }()
	default:
		return errors.Join(errors.New("invalid AF_GOVERNANCE"), listener.Close())
	}
	authService := auth.NewService(auth.NewPostgresStore(database.GORM))
	httpapi.RegisterAuthRoutes(router, authService)
	if os.Getenv("AF_WEB") == "1" {
		if err := httpapi.RegisterWeb(router, database.GORM, models, authService, metrics, extensions...); err != nil {
			return errors.Join(err, listener.Close())
		}
	}
	httpapi.RegisterInferenceRoutes(router, httpapi.GatewayLimit(cfg.Traffic.GatewayMaxInflight, metrics), authService, gateway.NewService(models, 30*time.Second), limiter, billing.New(database.GORM))
	server := &http.Server{
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	probeCtx, stopProbing := context.WithCancel(signals)
	probesDone := make(chan struct{})
	go func() {
		defer close(probesDone)
		endpoints.Probe(probeCtx)
	}()
	defer func() {
		stopProbing()
		<-probesDone
	}()
	ready.Store(true)
	served := make(chan error, 1)
	go func() {
		served <- server.Serve(listener)
	}()
	logger.Info("http listening", "addr", listener.Addr().String())

	select {
	case err := <-served:
		ready.Store(false)
		return errors.Join(fmt.Errorf("serve HTTP: %w", err), server.Close())
	case <-signals.Done():
		ready.Store(false)
	}

	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		return errors.Join(fmt.Errorf("shut down HTTP: %w", err), server.Close())
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP: %w", err)
	}
	return nil
}
