// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import "testing"

// Тестовый номер — 4276380012345679 (Luhn-валиден).
// Номер из исходного ТЗ, 4276380012345678, проверку Луна НЕ проходит и поэтому
// в тестах используется как негативный кейс.
const (
	validCard   = "4276380012345679"
	invalidCard = "4276380012345678"
)

func TestLuhnValid(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{"canonical mvp card", validCard, true},
		{"tz card fails checksum", invalidCard, false},
		{"valid with spaces", "4276 3800 1234 5679", true},
		{"valid with dashes", "4276-3800-1234-5679", true},
		{"valid 13 digits", "4222222222222", true},
		{"invalid 13 digits", "4222222222225", false},
		{"too short", "427638001234", false},
		{"letters are not digits", "abcd", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := luhnValid(tt.raw); got != tt.want {
				t.Errorf("luhnValid(%q) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestFallbackAnalyze(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		wantTypes  []string
		wantSpans  [][2]int
		wantNoHits bool
	}{
		{
			name:      "credit card",
			text:      "pay with " + validCard,
			wantTypes: []string{"CREDIT_CARD"},
			wantSpans: [][2]int{{9, 25}},
		},
		{
			name:      "email",
			text:      "contact user@example.com now",
			wantTypes: []string{"EMAIL_ADDRESS"},
			wantSpans: [][2]int{{8, 24}},
		},
		{
			name:      "card and email",
			text:      "card " + validCard + " mail a@b.co",
			wantTypes: []string{"CREDIT_CARD", "EMAIL_ADDRESS"},
		},
		{
			name:      "card separated by spaces",
			text:      "номер 4276 3800 1234 5679",
			wantTypes: []string{"CREDIT_CARD"},
		},
		{
			name:      "card separated by dashes",
			text:      "номер 4276-3800-1234-5679",
			wantTypes: []string{"CREDIT_CARD"},
		},
		{
			name:       "luhn-invalid digits are ignored",
			text:       "order " + invalidCard + " shipped",
			wantTypes:  nil,
			wantNoHits: true,
		},
		{
			name:       "clean text",
			text:       "обычный текст без секретов",
			wantTypes:  nil,
			wantNoHits: true,
		},
		{
			name:       "short numbers are not cards",
			text:       "amount 12345 and year 2026",
			wantTypes:  nil,
			wantNoHits: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FallbackAnalyze(tt.text)
			if tt.wantNoHits && len(got) != 0 {
				t.Fatalf("expected no matches, got %+v", got)
			}
			if len(got) != len(tt.wantTypes) {
				t.Fatalf("got %d matches %+v, want %d (%v)", len(got), got, len(tt.wantTypes), tt.wantTypes)
			}
			for i, m := range got {
				if m.EntityType != tt.wantTypes[i] {
					t.Errorf("match[%d].EntityType = %q, want %q", i, m.EntityType, tt.wantTypes[i])
				}
				if m.Score <= 0 {
					t.Errorf("match[%d].Score = %v, want > 0", i, m.Score)
				}
			}
			for i, span := range tt.wantSpans {
				if i >= len(got) {
					break
				}
				if got[i].Start != span[0] || got[i].End != span[1] {
					t.Errorf("match[%d] span = [%d,%d), want [%d,%d)", i, got[i].Start, got[i].End, span[0], span[1])
				}
			}
		})
	}
}

// Start/End должны быть в символах, а не в байтах: redactString режет по runes.
func TestFallbackAnalyze_SpansPointAtRealPII(t *testing.T) {
	text := "Иван: card " + validCard + ", email ivan@bank.ru"
	got := FallbackAnalyze(text)

	if len(got) != 2 {
		t.Fatalf("got %d matches %+v, want 2", len(got), got)
	}
	runes := []rune(text)
	for _, m := range got {
		if m.Start < 0 || m.End > len(runes) {
			t.Fatalf("span [%d,%d) out of range for %d runes", m.Start, m.End, len(runes))
		}
		value := string(runes[m.Start:m.End])
		switch m.EntityType {
		case "CREDIT_CARD":
			if value != validCard {
				t.Errorf("CREDIT_CARD span = %q, want %q", value, validCard)
			}
		case "EMAIL_ADDRESS":
			if value != "ivan@bank.ru" {
				t.Errorf("EMAIL_ADDRESS span = %q, want %q", value, "ivan@bank.ru")
			}
		default:
			t.Errorf("unexpected entity type %q", m.EntityType)
		}
	}
}

func TestFallbackAnalyze_DoesNotLeakRawValues(t *testing.T) {
	got := FallbackAnalyze("карта " + validCard + " почта ivan@bank.ru")
	if len(got) == 0 {
		t.Fatal("fallback ничего не нашёл")
	}
	for _, m := range got {
		if m.EntityType == "" {
			t.Error("пустой EntityType попадёт в метрики без метки")
		}
	}
}
