// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"regexp"
	"unicode/utf8"
)

type EntityMatch struct {
	EntityType string  `json:"entity_type"`
	Start      int     `json:"start"`
	End        int     `json:"end"`
	Score      float64 `json:"score"`
}

var (
	// RE2-совместимые регулярки для аварийного fallback при таймауте Presidio (>38ms)
	reCreditCard = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reEmail      = regexp.MustCompile(`[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
)

// Start/End в EntityMatch измеряются в символах (runes), как их возвращает Presidio.
// regexp.FindAllStringIndex даёт байтовые смещения, поэтому на тексте с кириллицей
// их обязательно пересчитывать — иначе redactString разрежет строку не в том месте.
func runeOffsets(text string, byteStart, byteEnd int) (int, int) {
	return utf8.RuneCountInString(text[:byteStart]), utf8.RuneCountInString(text[:byteEnd])
}

func FallbackAnalyze(text string) []EntityMatch {
	var out []EntityMatch

	for _, loc := range reCreditCard.FindAllStringIndex(text, -1) {
		if luhnValid(text[loc[0]:loc[1]]) {
			start, end := runeOffsets(text, loc[0], loc[1])
			out = append(out, EntityMatch{
				EntityType: "CREDIT_CARD",
				Start:      start,
				End:        end,
				Score:      0.90,
			})
		}
	}

	for _, loc := range reEmail.FindAllStringIndex(text, -1) {
		start, end := runeOffsets(text, loc[0], loc[1])
		out = append(out, EntityMatch{
			EntityType: "EMAIL_ADDRESS",
			Start:      start,
			End:        end,
			Score:      0.95,
		})
	}

	return out
}

func luhnValid(raw string) bool {
	var digits []int
	for i := 0; i < len(raw); i++ {
		if raw[i] >= '0' && raw[i] <= '9' {
			digits = append(digits, int(raw[i]-'0'))
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}
