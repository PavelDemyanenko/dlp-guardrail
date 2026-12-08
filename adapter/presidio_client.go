// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
	"unicode"
)

type PresidioClient struct {
	baseURL string
	client  *http.Client
	timeout time.Duration
}

type analyzeRequest struct {
	Text     string   `json:"text"`
	Language string   `json:"language"`
	Entities []string `json:"entities,omitempty"`
}

func NewPresidioClient(baseURL string, httpTimeout time.Duration) *PresidioClient {
	return &PresidioClient{
		baseURL: baseURL,
		timeout: httpTimeout,
		client: &http.Client{
			Timeout: httpTimeout,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 100,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

// Analyze определяет язык текста и выполняет один вызов Presidio.
// Возвращает найденные сущности и признак того, что результат получен локальным
// re2 fallback, а не от Presidio.
func (p *PresidioClient) Analyze(ctx context.Context, text string) ([]EntityMatch, bool, error) {
	return p.AnalyzeLang(ctx, detectLanguage(text), text)
}

// AnalyzeLang выполняет вызов Presidio для явно указанного языка. Используется
// при пакетной обработке: несколько строковых листьев одного языка анализируются
// одним запросом, чтобы не умножать задержку на число полей.
func (p *PresidioClient) AnalyzeLang(ctx context.Context, lang string, text string) ([]EntityMatch, bool, error) {
	start := time.Now()
	reqCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	payload, err := json.Marshal(analyzeRequest{
		Text:     text,
		Language: lang,
		Entities: []string{"CREDIT_CARD", "EMAIL_ADDRESS", "PERSON"},
	})
	if err != nil {
		return nil, false, err
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.baseURL+"/analyze", bytes.NewReader(payload))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(req)
	dlpLatencySeconds.WithLabelValues("presidio").Observe(time.Since(start).Seconds())
	if err != nil {
		// Таймаут или недоступность Presidio → немедленный локальный RE2 fallback
		return FallbackAnalyze(text), true, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return FallbackAnalyze(text), true, fmt.Errorf("presidio status %d", resp.StatusCode)
	}

	var matches []EntityMatch
	if err := json.NewDecoder(resp.Body).Decode(&matches); err != nil {
		return FallbackAnalyze(text), true, err
	}
	return matches, false, nil
}

func detectLanguage(s string) string {
	for _, r := range s {
		if unicode.Is(unicode.Cyrillic, r) {
			return "ru"
		}
	}
	return "en"
}
