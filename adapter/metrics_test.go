// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"testing"

	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// AGENTS.md §5: четыре имени метрик обязательны.
func TestRequiredMetricFamiliesExported(t *testing.T) {
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather failed: %v", err)
	}

	series := map[string]int{}
	for _, f := range families {
		series[f.GetName()] = len(f.GetMetric())
	}

	want := map[string]int{
		"dlp_requests_total":  len(metricDirections) * len(metricActions),
		"dlp_latency_seconds": len(metricStages),
		"dlp_blocked_total":   len(metricEntities),
		"dlp_masked_total":    len(metricEntities),
	}
	for name, wantSeries := range want {
		got, ok := series[name]
		if !ok {
			t.Errorf("метрика %q отсутствует в /metrics до появления трафика", name)
			continue
		}
		if got != wantSeries {
			t.Errorf("%q имеет %d серий, want %d", name, got, wantSeries)
		}
	}
}

func TestBlockedCounterIncrementsOnCard(t *testing.T) {
	before := counterValue(t, dlpBlockedTotal, "CREDIT_CARD")

	s := newTestServer()
	resp := s.handleRequestBody(context.Background(), "trace-metrics", &extprocv3.HttpBody{
		Body: []byte(`{"message":"pay with 4276380012345679"}`),
	})
	if resp.GetImmediateResponse() == nil {
		t.Fatal("ожидался BLOCK, метрика проверена не будет")
	}

	after := counterValue(t, dlpBlockedTotal, "CREDIT_CARD")
	if after != before+1 {
		t.Errorf("dlp_blocked_total{entity_type=\"CREDIT_CARD\"}: %v → %v, want +1", before, after)
	}
}

func TestMaskedCounterIncrementsOnEmail(t *testing.T) {
	before := counterValue(t, dlpMaskedTotal, "EMAIL_ADDRESS")

	s := newTestServer()
	s.handleResponseBody(context.Background(), "trace-metrics-2", &extprocv3.HttpBody{
		Body: []byte(`{"email":"user@example.com"}`),
	})

	after := counterValue(t, dlpMaskedTotal, "EMAIL_ADDRESS")
	if after != before+1 {
		t.Errorf("dlp_masked_total{entity_type=\"EMAIL_ADDRESS\"}: %v → %v, want +1", before, after)
	}
}

func counterValue(t *testing.T, vec *prometheus.CounterVec, entityType string) float64 {
	t.Helper()
	m, err := vec.GetMetricWithLabelValues(entityType)
	if err != nil {
		t.Fatalf("GetMetricWithLabelValues: %v", err)
	}
	var pb dto.Metric
	if err := m.Write(&pb); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	return pb.GetCounter().GetValue()
}
