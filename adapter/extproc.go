// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocfilterv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
)

type GuardrailServer struct {
	extprocv3.UnimplementedExternalProcessorServer
	presidio         *PresidioClient
	internalDeadline time.Duration
	logger           *slog.Logger
}

func NewGuardrailServer(presidio *PresidioClient, internalDeadline time.Duration, logger *slog.Logger) *GuardrailServer {
	return &GuardrailServer{
		presidio:         presidio,
		internalDeadline: internalDeadline,
		logger:           logger,
	}
}

func (s *GuardrailServer) Process(stream extprocv3.ExternalProcessor_ProcessServer) error {
	ctx := stream.Context()
	traceID := ""

	for {
		req, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		var resp *extprocv3.ProcessingResponse

		switch v := req.Request.(type) {
		case *extprocv3.ProcessingRequest_RequestHeaders:
			traceID = headerValue(v.RequestHeaders.GetHeaders(), "x-request-id")
			resp = s.handleRequestHeaders(v.RequestHeaders)

		case *extprocv3.ProcessingRequest_RequestBody:
			resp = s.handleRequestBody(ctx, traceID, v.RequestBody)

		case *extprocv3.ProcessingRequest_ResponseHeaders:
			resp = s.handleResponseHeaders(v.ResponseHeaders)

		case *extprocv3.ProcessingRequest_ResponseBody:
			resp = s.handleResponseBody(ctx, traceID, v.ResponseBody)

		default:
			resp = &extprocv3.ProcessingResponse{}
		}

		if err := stream.Send(resp); err != nil {
			return err
		}
	}
}

// Буферизуем тело запроса только для application/json.
func (s *GuardrailServer) handleRequestHeaders(h *extprocv3.HttpHeaders) *extprocv3.ProcessingResponse {
	ct := strings.ToLower(headerValue(h.GetHeaders(), "content-type"))
	mode := extprocfilterv3.ProcessingMode_NONE
	if strings.Contains(ct, "application/json") {
		mode = extprocfilterv3.ProcessingMode_BUFFERED
	}
	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestHeaders{
			RequestHeaders: &extprocv3.HeadersResponse{},
		},
		ModeOverride: &extprocfilterv3.ProcessingMode{
			RequestBodyMode: mode,
		},
	}
}

// Инспекция RequestBody (BLOCK 422 при карте, MASK при email).
func (s *GuardrailServer) handleRequestBody(ctx context.Context, traceID string, body *extprocv3.HttpBody) *extprocv3.ProcessingResponse {
	start := time.Now()
	inspectCtx, cancel := context.WithTimeout(ctx, s.internalDeadline)
	defer cancel()

	outcome, err := InspectAndMutateJSON(inspectCtx, body.GetBody(), s.presidio, true)
	latency := time.Since(start)
	dlpLatencySeconds.WithLabelValues("request_body").Observe(latency.Seconds())
	dlpRequestsTotal.WithLabelValues("request", outcome.Action).Inc()

	s.logger.Info("dlp_decision",
		"trace_id", traceID,
		"direction", "request",
		"action", outcome.Action,
		"entities", outcome.Entities,
		"fallback", outcome.UsedFallback,
		"latency_ms", latency.Milliseconds(),
		"parse_error", err != nil,
	)

	if outcome.Action == "BLOCK" {
		blockBody := []byte(`{"error":"DLP_POLICY_VIOLATION","message":"Sensitive payment data blocked"}`)
		return &extprocv3.ProcessingResponse{
			Response: &extprocv3.ProcessingResponse_ImmediateResponse{
				ImmediateResponse: &extprocv3.ImmediateResponse{
					Status: &typev3.HttpStatus{Code: typev3.StatusCode_UnprocessableEntity},
					Headers: &extprocv3.HeaderMutation{
						SetHeaders: []*corev3.HeaderValueOption{
							{Header: &corev3.HeaderValue{Key: "content-type", RawValue: []byte("application/json")}},
						},
					},
					Body: blockBody,
				},
			},
		}
	}

	if outcome.Action == "MASK" {
		return &extprocv3.ProcessingResponse{
			Response: &extprocv3.ProcessingResponse_RequestBody{
				RequestBody: &extprocv3.BodyResponse{
					Response: &extprocv3.CommonResponse{
						HeaderMutation: &extprocv3.HeaderMutation{
							SetHeaders: []*corev3.HeaderValueOption{
								{Header: &corev3.HeaderValue{
									Key:      "content-length",
									RawValue: []byte(strconv.Itoa(len(outcome.MutatedBody))),
								}},
							},
						},
						BodyMutation: &extprocv3.BodyMutation{
							Mutation: &extprocv3.BodyMutation_Body{Body: outcome.MutatedBody},
						},
					},
				},
			},
		}
	}

	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestBody{
			RequestBody: &extprocv3.BodyResponse{},
		},
	}
}

// КРИТИЧНО: Response-Side Buffering Handshake.
// Одновременно включаем BUFFERED и удаляем content-length до передачи тела.
func (s *GuardrailServer) handleResponseHeaders(h *extprocv3.HttpHeaders) *extprocv3.ProcessingResponse {
	ct := strings.ToLower(headerValue(h.GetHeaders(), "content-type"))
	if !strings.Contains(ct, "application/json") {
		return &extprocv3.ProcessingResponse{
			Response: &extprocv3.ProcessingResponse_ResponseHeaders{
				ResponseHeaders: &extprocv3.HeadersResponse{},
			},
			ModeOverride: &extprocfilterv3.ProcessingMode{
				ResponseBodyMode: extprocfilterv3.ProcessingMode_NONE,
			},
		}
	}

	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseHeaders{
			ResponseHeaders: &extprocv3.HeadersResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation: &extprocv3.HeaderMutation{
						RemoveHeaders: []string{"content-length"},
					},
				},
			},
		},
		ModeOverride: &extprocfilterv3.ProcessingMode{
			ResponseBodyMode: extprocfilterv3.ProcessingMode_BUFFERED,
		},
	}
}

// Инспекция и мутация ResponseBody + пересчёт content-length.
func (s *GuardrailServer) handleResponseBody(ctx context.Context, traceID string, body *extprocv3.HttpBody) *extprocv3.ProcessingResponse {
	start := time.Now()
	inspectCtx, cancel := context.WithTimeout(ctx, s.internalDeadline)
	defer cancel()

	outcome, err := InspectAndMutateJSON(inspectCtx, body.GetBody(), s.presidio, false)
	latency := time.Since(start)
	dlpLatencySeconds.WithLabelValues("response_body").Observe(latency.Seconds())
	dlpRequestsTotal.WithLabelValues("response", outcome.Action).Inc()

	s.logger.Info("dlp_decision",
		"trace_id", traceID,
		"direction", "response",
		"action", outcome.Action,
		"entities", outcome.Entities,
		"fallback", outcome.UsedFallback,
		"latency_ms", latency.Milliseconds(),
		"parse_error", err != nil,
	)

	finalBody := outcome.MutatedBody
	if len(finalBody) == 0 {
		finalBody = body.GetBody()
	}

	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseBody{
			ResponseBody: &extprocv3.BodyResponse{
				Response: &extprocv3.CommonResponse{
					HeaderMutation: &extprocv3.HeaderMutation{
						SetHeaders: []*corev3.HeaderValueOption{
							{Header: &corev3.HeaderValue{
								Key:      "content-length",
								RawValue: []byte(strconv.Itoa(len(finalBody))),
							}},
						},
					},
					BodyMutation: &extprocv3.BodyMutation{
						Mutation: &extprocv3.BodyMutation_Body{Body: finalBody},
					},
				},
			},
		},
	}
}

func headerValue(hm *corev3.HeaderMap, key string) string {
	if hm == nil {
		return ""
	}
	for _, h := range hm.GetHeaders() {
		if strings.EqualFold(h.GetKey(), key) {
			if len(h.GetRawValue()) > 0 {
				return string(h.GetRawValue())
			}
			return h.GetValue()
		}
	}
	return ""
}
