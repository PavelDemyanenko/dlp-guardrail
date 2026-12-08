// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"
)

// Тестовый номер карты обязан проходить проверку Луна: и Presidio
// (CreditCardRecognizer.validate_result -> __luhn_checksum), и re2 fallback
// отбрасывают невалидные номера.
const (
	testCard  = "4276380012345679"
	testEmail = "ivan.petrov@example.ru"
	testName  = "Иван Петров"
)

type inspectRequest struct {
	Text string `json:"text"`
}

type inspectResponse struct {
	Original  string   `json:"original"`
	Masked    string   `json:"masked"`
	Entities  []string `json:"entities"`
	LatencyMs int64    `json:"latency_ms"`
	Action    string   `json:"action"`
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	mux := http.NewServeMux()

	// POST /api/echo — возвращает тело запроса обратно в JSON-обёртке
	mux.HandleFunc("POST /api/echo", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, `{"error":"read_failed"}`, http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{
			"received":     string(body),
			"content_type": r.Header.Get("Content-Type"),
			"timestamp":    time.Now().UTC().Format(time.RFC3339),
		})
	})

	// GET /api/user — возвращает JSON с тестовыми данными (email, карта)
	mux.HandleFunc("GET /api/user", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"id":    "usr-1042",
			"name":  testName,
			"email": testEmail,
			"card":  testCard,
		})
	})

	// POST /api/demo/inspect — эндпоинт за Envoy Gateway.
	// Решение BLOCK/MASK принимает адаптер в ext_proc, а не это приложение:
	//   - при BLOCK (карта в теле запроса) Envoy вернёт HTTP 422, запрос сюда не дойдёт;
	//   - при MASK адаптер перепишет строковые листья уже в теле этого ответа.
	// Поэтому поля original и masked уходят отсюда одинаковыми, а замаскированным
	// оказывается всё тело ответа. Демо-страница обязана показывать
	// исходный текст из своего локального ввода, а не из поля original.
	mux.HandleFunc("POST /api/demo/inspect", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var req inspectRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid_json"}`, http.StatusBadRequest)
			return
		}
		writeJSON(w, inspectResponse{
			Original:  req.Text,
			Masked:    req.Text,
			Entities:  []string{},
			LatencyMs: time.Since(start).Milliseconds(),
			Action:    "ALLOW",
		})
	})

	// GET /api/demo/sample — пример JSON для формы демо-страницы.
	// Отдаётся в обход DLP-политики отдельным HTTPRoute, иначе пример приходил бы
	// уже замаскированным.
	mux.HandleFunc("GET /api/demo/sample", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"customer": testName,
			"email":    testEmail,
			"comment":  "Оплата заказа картой " + testCard,
		})
	})

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	addr := envOrDefault("ADDR", ":8080")
	logger.Info("demo_app_started", "addr", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		logger.Error("demo_app_failed", "error", err)
		os.Exit(1)
	}
}

// writeJSON сериализует ответ без HTML-экранирования. Штатный json.Encoder
// заменяет "<" и ">" на \u003c и \u003e, из-за чего теги маскирования
// (<EMAIL_ADDRESS>) становятся нечитаемыми и не находятся поиском по телу.
// То же решение, что и в адаптере: байт-точность без пересериализации.
func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
