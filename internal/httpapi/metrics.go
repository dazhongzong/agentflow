package httpapi

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/dazhongzong/agentflow/internal/routing"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics owns a private registry. No tenant, credential, body, raw path or
// request identifier is ever used as a label.
type RecordFunc func(routing.Trace, string, string, time.Duration, time.Duration, time.Duration, time.Duration, time.Duration, bool)
type Metrics struct {
	ByModel                   map[string]RecordFunc
	trend                     trafficTrend
	pool                      *routing.Pool
	workers                   map[string]func() (string, int)
	OnChat, OnQwen            func(routing.Trace, string, string, time.Duration, time.Duration, time.Duration, time.Duration, time.Duration, bool)
	registry                  *prometheus.Registry
	attempts                  *prometheus.CounterVec
	timing                    *prometheus.HistogramVec
	active, gatewayInflight   prometheus.Gauge
	requests, tokens, billing *prometheus.CounterVec
	duration, stage           *prometheus.HistogramVec
	ttft                      prometheus.Histogram
	cleanup, dropped          prometheus.Counter
}

func NewMetrics(db *sql.DB) *Metrics {
	buckets := []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 15, 30, 60, 120}
	m := &Metrics{
		registry:        prometheus.NewRegistry(),
		attempts:        prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agentflow_attempts_total", Help: "Provider attempts per configured instance."}, []string{"endpoint", "mode", "order", "result"}),
		timing:          prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "agentflow_attempt_seconds", Help: "Provider durations and successful first-content timing.", Buckets: buckets}, []string{"endpoint", "mode", "phase"}),
		gatewayInflight: prometheus.NewGauge(prometheus.GaugeOpts{Name: "agentflow_gateway_inflight", Help: "Chat requests holding a process-wide gateway slot."}),
		active:          prometheus.NewGauge(prometheus.GaugeOpts{Name: "agentflow_chat_inflight", Help: "Chat handlers including admission and cleanup."}),
		requests:        prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agentflow_chat_requests_total", Help: "Completed chat handlers, including errors after SSE headers."}, []string{"mode", "status", "outcome"}),
		duration:        prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "agentflow_chat_duration_seconds", Help: "Chat handler time through cleanup.", Buckets: buckets}, []string{"mode"}),
		stage:           prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "agentflow_chat_stage_seconds", Help: "Elapsed time of individual quota and ledger calls.", Buckets: buckets}, []string{"stage"}),
		ttft:            prometheus.NewHistogram(prometheus.HistogramOpts{Name: "agentflow_chat_ttft_seconds", Help: "Time to first flushed nonempty SSE content.", Buckets: buckets}),
		tokens:          prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agentflow_chat_tokens_total", Help: "Validated provider usage independent of billing acknowledgement."}, []string{"direction"}),
		billing:         prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agentflow_billing_results_total", Help: "Budget operation acknowledgements, not durable ledger states."}, []string{"result"}),
		cleanup:         prometheus.NewCounter(prometheus.CounterOpts{Name: "agentflow_quota_cleanup_errors_total", Help: "Unconfirmed Redis cleanups."}),
		dropped:         prometheus.NewCounter(prometheus.CounterOpts{Name: "agentflow_log_dropped_total", Help: "Access log lines dropped on backpressure or output error."}),
	}
	m.registry.MustRegister(m.attempts, m.timing, m.active, m.gatewayInflight, m.requests, m.duration, m.stage, m.ttft, m.tokens, m.billing, m.cleanup, m.dropped,
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}), collectors.NewGoCollector())
	if db != nil {
		m.registry.MustRegister(collectors.NewDBStatsCollector(db, "gateway"), newBalances(db))
	}
	return m
}

// RegisterScrape is opt-in on the existing loopback listener. This secret
// cannot match either class of issued credentials.
func (m *Metrics) RegisterScrape(r *gin.Engine, secret string) error {
	if secret == "" {
		return nil
	}
	if !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(secret) {
		return errors.New("AF_METRICS_TOKEN must contain 64 lowercase hex characters")
	}
	handler := promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{MaxRequestsInFlight: 1, Timeout: 2 * time.Second})
	r.GET("/metrics", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if subtle.ConstantTimeCompare([]byte(bearer(c.Request)), []byte(secret)) != 1 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(c.Writer, c.Request)
	})
	return nil
}

// Read the authoritative totals only on a scrape. Never infer a charge from
// HTTP success or the current price, especially after a lost COMMIT reply.
type balances struct {
	db              *sql.DB
	up, spent, held *prometheus.Desc
}

func newBalances(db *sql.DB) balances {
	return balances{db,
		prometheus.NewDesc("agentflow_billing_snapshot_up", "Whether this scrape read balances.", nil, nil),
		prometheus.NewDesc("agentflow_billing_spent_microunits", "Sum of committed simulated spend across accounts.", nil, nil),
		prometheus.NewDesc("agentflow_billing_held_microunits", "Sum of held simulated funds across accounts.", nil, nil)}
}

func (b balances) Describe(ch chan<- *prometheus.Desc) {
	ch <- b.up
	ch <- b.spent
	ch <- b.held
}

func (b balances) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	var spent, held float64
	err := b.db.QueryRowContext(ctx, "SELECT coalesce(sum(spent),0), coalesce(sum(held),0) FROM accounts").Scan(&spent, &held)
	if err != nil {
		ch <- prometheus.MustNewConstMetric(b.up, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(b.up, prometheus.GaugeValue, 1)
	ch <- prometheus.MustNewConstMetric(b.spent, prometheus.GaugeValue, spent)
	ch <- prometheus.MustNewConstMetric(b.held, prometheus.GaugeValue, held)
}
