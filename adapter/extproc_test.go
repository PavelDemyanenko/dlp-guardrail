// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strconv"
	"testing"
	"time"
	"unicode/utf8"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocfilterv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
)

func newTestServer() *GuardrailServer {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	return NewGuardrailServer(deadClient(), 52*time.Millisecond, logger)
}

func headerMap(kv ...string) *corev3.HeaderMap {
	hm := &corev3.HeaderMap{}
	for i := 0; i+1 < len(kv); i += 2 {
		hm.Headers = append(hm.Headers, &corev3.HeaderValue{
			Key:      kv[i],
			RawValue: []byte(kv[i+1]),
		})
	}
	return hm
}

func setHeaderValue(t *testing.T, hm *extprocv3.HeaderMutation, key string) string {
	t.Helper()
	for _, opt := range hm.GetSetHeaders() {
		h := opt.GetHeader()
		if h.GetKey() != key {
			continue
		}
		if v := string(h.GetRawValue()); v != "" {
			return v
		}
		return h.GetValue()
	}
	t.Fatalf("header %q is not set in mutation %+v", key, hm)
	return ""
}

func TestHandleRequestHeaders(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		omitHeader  bool
		want        extprocfilterv3.ProcessingMode_BodySendMode
	}{
		{"json", "application/json", false, extprocfilterv3.ProcessingMode_BUFFERED},
		{"json with charset", "application/json; charset=utf-8", false, extprocfilterv3.ProcessingMode_BUFFERED},
		{"json uppercase", "Application/JSON", false, extprocfilterv3.ProcessingMode_BUFFERED},
		{"plain text", "text/plain", false, extprocfilterv3.ProcessingMode_NONE},
		{"multipart", "multipart/form-data; boundary=x", false, extprocfilterv3.ProcessingMode_NONE},
		{"no content-type", "", true, extprocfilterv3.ProcessingMode_NONE},
	}

	s := newTestServer()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hm *corev3.HeaderMap
			if !tt.omitHeader {
				hm = headerMap("content-type", tt.contentType)
			}
			resp := s.handleRequestHeaders(&extprocv3.HttpHeaders{Headers: hm})

			if resp.GetRequestHeaders() == nil {
				t.Fatal("response is not a HeadersResponse")
			}
			if got := resp.GetModeOverride().GetRequestBodyMode(); got != tt.want {
				t.Errorf("RequestBodyMode = %v, want %v", got, tt.want)
			}
			if resp.GetModeOverride().GetResponseBodyMode() != extprocfilterv3.ProcessingMode_NONE {
				t.Error("на фазе RequestHeaders режим тела ответа менять нельзя")
			}
		})
	}
}

// Инвариант: BUFFERED и удаление content-length обязаны быть в одном ProcessingResponse.
func TestHandleResponseHeaders_BufferingHandshake(t *testing.T) {
	s := newTestServer()
	resp := s.handleResponseHeaders(&extprocv3.HttpHeaders{
		Headers: headerMap("content-type", "application/json", "content-length", "42"),
	})

	if resp.GetResponseHeaders() == nil {
		t.Fatal("response is not a ResponseHeaders response")
	}
	if got := resp.GetModeOverride().GetResponseBodyMode(); got != extprocfilterv3.ProcessingMode_BUFFERED {
		t.Errorf("ResponseBodyMode = %v, want BUFFERED", got)
	}

	removed := resp.GetResponseHeaders().GetResponse().GetHeaderMutation().GetRemoveHeaders()
	if len(removed) != 1 || removed[0] != "content-length" {
		t.Fatalf("RemoveHeaders = %v, want [content-length]", removed)
	}
	if len(resp.GetResponseHeaders().GetResponse().GetHeaderMutation().GetSetHeaders()) != 0 {
		t.Error("на фазе заголовков content-length ещё не выставляется")
	}
}

func TestHandleResponseHeaders_NonJSON(t *testing.T) {
	s := newTestServer()
	resp := s.handleResponseHeaders(&extprocv3.HttpHeaders{
		Headers: headerMap("content-type", "text/plain"),
	})

	if got := resp.GetModeOverride().GetResponseBodyMode(); got != extprocfilterv3.ProcessingMode_NONE {
		t.Errorf("ResponseBodyMode = %v, want NONE", got)
	}
	if resp.GetResponseHeaders().GetResponse() != nil {
		t.Error("для не-JSON мутация заголовков не требуется")
	}
}

func TestHandleRequestBody_BlockReturns422(t *testing.T) {
	s := newTestServer()
	resp := s.handleRequestBody(context.Background(), "trace-1", &extprocv3.HttpBody{
		Body: []byte(`{"message":"pay with 4276380012345679"}`),
	})

	imm := resp.GetImmediateResponse()
	if imm == nil {
		t.Fatalf("expected ImmediateResponse, got %+v", resp.GetResponse())
	}
	if imm.GetStatus().GetCode() != typev3.StatusCode_UnprocessableEntity {
		t.Errorf("status = %v, want 422 UnprocessableEntity", imm.GetStatus().GetCode())
	}

	var body map[string]string
	if err := json.Unmarshal(imm.GetBody(), &body); err != nil {
		t.Fatalf("block body is not valid JSON: %v", err)
	}
	if body["error"] != "DLP_POLICY_VIOLATION" {
		t.Errorf("error = %q, want DLP_POLICY_VIOLATION", body["error"])
	}
	if ct := setHeaderValue(t, imm.GetHeaders(), "content-type"); ct != "application/json" {
		t.Errorf("content-type = %q, want application/json", ct)
	}
}

func TestHandleRequestBody_MaskRewritesBodyAndContentLength(t *testing.T) {
	s := newTestServer()
	resp := s.handleRequestBody(context.Background(), "trace-2", &extprocv3.HttpBody{
		Body: []byte(`{"email":"user@example.com"}`),
	})

	common := resp.GetRequestBody().GetResponse()
	if common == nil {
		t.Fatal("expected BodyResponse with CommonResponse")
	}
	newBody := common.GetBodyMutation().GetBody()
	if len(newBody) == 0 {
		t.Fatal("body mutation is empty")
	}
	if got := decodeField(t, newBody, "email"); got != "<EMAIL_ADDRESS>" {
		t.Errorf("email = %q, want <EMAIL_ADDRESS>", got)
	}
	if cl := setHeaderValue(t, common.GetHeaderMutation(), "content-length"); cl != strconv.Itoa(len(newBody)) {
		t.Errorf("content-length = %q, want %d", cl, len(newBody))
	}
}

func TestHandleRequestBody_AllowKeepsBodyIntact(t *testing.T) {
	s := newTestServer()
	resp := s.handleRequestBody(context.Background(), "trace-3", &extprocv3.HttpBody{
		Body: []byte(`{"message":"nothing sensitive"}`),
	})

	if resp.GetImmediateResponse() != nil {
		t.Fatal("чистый запрос не должен блокироваться")
	}
	common := resp.GetRequestBody().GetResponse()
	if common.GetBodyMutation() != nil {
		t.Errorf("ALLOW не должен менять тело, got %+v", common.GetBodyMutation())
	}
}

// Критический тест Response Handshake: длина тела ответа меняется,
// content-length обязан точно совпасть с байтовой длиной нового тела.
func TestHandleResponseBody_ContentLengthMatchesMutatedBody(t *testing.T) {
	original := []byte(`{"email":"user@example.com","card":"4276380012345679","note":"clean"}`)

	s := newTestServer()
	resp := s.handleResponseBody(context.Background(), "trace-4", &extprocv3.HttpBody{Body: original})

	common := resp.GetResponseBody().GetResponse()
	if common == nil {
		t.Fatal("expected BodyResponse with CommonResponse")
	}
	newBody := common.GetBodyMutation().GetBody()
	if len(newBody) == len(original) {
		t.Error("маскирование не изменило длину тела — тест не проверяет handshake")
	}

	cl := setHeaderValue(t, common.GetHeaderMutation(), "content-length")
	want := strconv.Itoa(len(newBody))
	if cl != want {
		t.Errorf("content-length = %q, want %q (len нового тела в байтах)", cl, want)
	}

	var parsed map[string]string
	if err := json.Unmarshal(newBody, &parsed); err != nil {
		t.Fatalf("mutated body is not valid JSON (%v): %s", err, newBody)
	}
	if parsed["email"] != "<EMAIL_ADDRESS>" {
		t.Errorf("email = %q, want <EMAIL_ADDRESS>", parsed["email"])
	}
	if parsed["card"] != "<CREDIT_CARD>" {
		t.Errorf("card = %q, want <CREDIT_CARD> (на стороне ответа карта маскируется)", parsed["card"])
	}
	if parsed["note"] != "clean" {
		t.Errorf("note = %q, want clean", parsed["note"])
	}
}

func TestHandleResponseBody_NeverBlocks(t *testing.T) {
	s := newTestServer()
	resp := s.handleResponseBody(context.Background(), "trace-5", &extprocv3.HttpBody{
		Body: []byte(`{"card":"4276380012345679"}`),
	})
	if resp.GetImmediateResponse() != nil {
		t.Error("ответная сторона не должна отдавать ImmediateResponse")
	}
	if resp.GetResponseBody().GetResponse() == nil {
		t.Error("expected CommonResponse для тела ответа")
	}
}

func TestHandleResponseBody_ContentLengthIsByteLengthNotRuneLength(t *testing.T) {
	// Кириллица: длина в байтах и в символах различается — проверяем, что
	// content-length считается именно в байтах.
	original := []byte(`{"fio":"Иван Петров","email":"ivan@bank.ru"}`)

	s := newTestServer()
	resp := s.handleResponseBody(context.Background(), "trace-6", &extprocv3.HttpBody{Body: original})

	common := resp.GetResponseBody().GetResponse()
	newBody := common.GetBodyMutation().GetBody()
	cl := setHeaderValue(t, common.GetHeaderMutation(), "content-length")

	if n := utf8.RuneCount(newBody); n == len(newBody) {
		t.Fatalf("тело не содержит многобайтовых символов, тест теряет смысл: %s", newBody)
	}
	if want := strconv.Itoa(len(newBody)); cl != want {
		t.Errorf("content-length = %q, want %q (байт, не символов)", cl, want)
	}
	if decodeField(t, newBody, "email") != "<EMAIL_ADDRESS>" {
		t.Errorf("email не замаскирован в %s", newBody)
	}
}

func TestHeaderValue(t *testing.T) {
	hm := headerMap("Content-Type", "application/json", "x-empty", "")
	if got := headerValue(hm, "content-type"); got != "application/json" {
		t.Errorf("headerValue(content-type) = %q, want application/json", got)
	}
	if got := headerValue(hm, "missing"); got != "" {
		t.Errorf("headerValue(missing) = %q, want empty", got)
	}
	if got := headerValue(nil, "content-type"); got != "" {
		t.Errorf("headerValue(nil) = %q, want empty", got)
	}

	legacy := &corev3.HeaderMap{Headers: []*corev3.HeaderValue{{Key: "x-request-id", Value: "abc"}}}
	if got := headerValue(legacy, "x-request-id"); got != "abc" {
		t.Errorf("headerValue(x-request-id) = %q, want abc", got)
	}
}
