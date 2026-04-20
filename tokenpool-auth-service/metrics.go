package main

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	authRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "auth_requests_total",
			Help: "Total auth decisions by status and reason.",
		},
		[]string{"status", "reason", "service_class"},
	)

	authLatencySeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "auth_latency_seconds",
			Help:    "Latency of the admission decision.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0},
		},
		[]string{"service_class"},
	)

	entitlementInFlight = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "auth_entitlement_in_flight",
			Help: "In-flight requests currently charged to an entitlement.",
		},
		[]string{"entitlement_id"},
	)

	poolInFlight = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "auth_pool_in_flight",
			Help: "In-flight requests currently charged to a pool, by class.",
		},
		[]string{"pool_id", "class"},
	)

	throttleTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "auth_throttle_total",
			Help: "Requests denied with HTTP 429, by reason.",
		},
		[]string{"entitlement_id", "reason"},
	)
)

func init() {
	prometheus.MustRegister(
		authRequestsTotal,
		authLatencySeconds,
		entitlementInFlight,
		poolInFlight,
		throttleTotal,
	)
}

// MetricsHandler exposes /metrics for Prometheus scraping.
func MetricsHandler() http.Handler {
	return promhttp.Handler()
}
