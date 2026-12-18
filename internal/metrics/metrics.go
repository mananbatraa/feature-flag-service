// Package metrics defines the server's Prometheus metrics.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/mananbatraa/feature-flag-service/internal/stream"
)

// Metrics holds the collectors on a private registry.
type Metrics struct {
	Registry      *prometheus.Registry
	requests      *prometheus.CounterVec
	latency       *prometheus.HistogramVec
	streams       *prometheus.GaugeVec
	RateLimited   *prometheus.CounterVec
	AdminWatchers prometheus.Gauge
	events        *prometheus.CounterVec
	dropped       prometheus.Counter
	Evaluations   *prometheus.CounterVec
	ConfigChanges *prometheus.CounterVec
}

// New registers all collectors.
func New() *Metrics {
	r := prometheus.NewRegistry()
	m := &Metrics{
		Registry: r,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ffs_http_requests_total", Help: "HTTP requests by route and status code.",
		}, []string{"route", "code"}),
		latency: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "ffs_http_request_duration_seconds", Help: "HTTP request latency by route (streams excluded).",
			Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1},
		}, []string{"route"}),
		streams: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ffs_sse_connections", Help: "Open SDK streaming connections, by environment.",
		}, []string{"env"}),
		RateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ffs_sdk_rate_limited_total", Help: "SDK requests rejected with 429, by route.",
		}, []string{"route"}),
		AdminWatchers: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "ffs_admin_event_streams", Help: "Open dashboard change-event streams.",
		}),
		events: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ffs_sse_events_total", Help: "Events fanned out to SDK streams, by event type.",
		}, []string{"event"}),
		dropped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ffs_sse_slow_consumers_dropped_total", Help: "Streams closed because the client fell behind.",
		}),
		Evaluations: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ffs_server_evaluations_total", Help: "Flag evaluations served by the /evaluate endpoints, by reason.",
		}, []string{"reason"}),
		ConfigChanges: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ffs_changes_total", Help: "Committed changes applied to the in-memory rulesets, by kind.",
		}, []string{"kind"}),
	}
	r.MustRegister(m.requests, m.latency, m.streams, m.RateLimited, m.AdminWatchers, m.events, m.dropped, m.Evaluations, m.ConfigChanges,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// HubMetrics adapts the collectors to the hub's hooks.
func (m *Metrics) HubMetrics() stream.Metrics {
	return stream.Metrics{
		Subscribers: func(env string, d int) { m.streams.WithLabelValues(env).Add(float64(d)) },
		Published:   func(ev string) { m.events.WithLabelValues(ev).Inc() },
		Dropped:     func() { m.dropped.Inc() },
	}
}

// Handler serves /metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
}

// Observe records one request.
func (m *Metrics) Observe(route string, code int, d time.Duration, streaming bool) {
	m.requests.WithLabelValues(route, strconv.Itoa(code)).Inc()
	if !streaming {
		m.latency.WithLabelValues(route).Observe(d.Seconds())
	}
}
