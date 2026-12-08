// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	dlpRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dlp_requests_total",
		Help: "Total HTTP payloads inspected by direction and action",
	}, []string{"direction", "action"})

	dlpLatencySeconds = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "dlp_latency_seconds",
		Help:    "Processing latency per stage in seconds",
		Buckets: []float64{0.002, 0.005, 0.01, 0.02, 0.035, 0.05, 0.065, 0.1, 0.2},
	}, []string{"stage"})

	dlpBlockedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dlp_blocked_total",
		Help: "Total blocked requests by entity type",
	}, []string{"entity_type"})

	dlpMaskedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "dlp_masked_total",
		Help: "Total masked entities by entity type",
	}, []string{"entity_type"})
)

var (
	metricDirections = []string{"request", "response"}
	metricActions    = []string{"ALLOW", "MASK", "BLOCK"}
	metricStages     = []string{"presidio", "request_body", "response_body"}
	metricEntities   = []string{"CREDIT_CARD", "EMAIL_ADDRESS", "PERSON"}
)

// client_golang не отдаёт семейство меток, пока не создана ни одна дочерняя серия,
// а неиспользованные комбинации не появляются никогда. Без пред-инициализации
// Prometheus и Grafana показывают «No data» вместо нулей — в том числе на свежем
// стенде до первого запроса и для сценариев без единого BLOCK.
func init() {
	for _, direction := range metricDirections {
		for _, action := range metricActions {
			dlpRequestsTotal.WithLabelValues(direction, action)
		}
	}
	for _, stage := range metricStages {
		dlpLatencySeconds.WithLabelValues(stage)
	}
	for _, entityType := range metricEntities {
		dlpBlockedTotal.WithLabelValues(entityType)
		dlpMaskedTotal.WithLabelValues(entityType)
	}
}
