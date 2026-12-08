// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

type InspectionOutcome struct {
	Action       string // ALLOW | MASK | BLOCK
	MutatedBody  []byte
	Entities     []string
	UsedFallback bool
}

// stringLeaf — строка JSON, стоящая в позиции значения (а не ключа объекта),
// вместе с её точными байтовыми границами в исходном документе.
type stringLeaf struct {
	start int    // смещение открывающей кавычки
	end   int    // смещение сразу после закрывающей кавычки
	value string // декодированное значение
}

// jsonFrame — состояние одного уровня вложенности при обходе потока токенов.
type jsonFrame struct {
	isObject  bool
	expectKey bool
}

// batchEntry — положение одного листа внутри склеенного текста, переданного
// в Presidio одним запросом. Смещения в рунах, как и у Presidio.
type batchEntry struct {
	leafIdx   int
	runeStart int
	runeEnd   int
}

// batchSeparator разъединяет листья в склеенном тексте. Перевод строки не входит
// ни в один из паттернов детекции (email, номер карты), поэтому совпадение не
// может «склеиться» из двух разных полей.
const batchSeparator = "\n"

// InspectAndMutateJSON обходит только строковые листья JSON и заменяет найденные
// в них PII, вшивая новые литералы обратно по байтовым смещениям. Всё остальное —
// порядок ключей, пробелы, формат чисел, экранирование незатронутых строк —
// сохраняется байт в байт, поэтому прокси не искажает полезную нагрузку.
//
// Листья одного языка анализируются ОДНИМ вызовом Presidio: последовательный
// обход по одному полю на запрос умножал задержку на число полей и на четырёх
// полях уже исчерпывал внутренний дедлайн 52ms, из-за чего хвост документа
// молча досматривался re2 fallback (не знающим PERSON).
func InspectAndMutateJSON(ctx context.Context, raw []byte, analyzer *PresidioClient, blockCards bool) (InspectionOutcome, error) {
	leaves, err := collectStringLeaves(raw)
	if err != nil {
		return InspectionOutcome{Action: "ALLOW", MutatedBody: raw}, err
	}

	outcome := InspectionOutcome{Action: "ALLOW"}
	entitySet := map[string]struct{}{}

	matchesByLeaf, usedFallback, err := analyzeLeaves(ctx, leaves, analyzer)
	if err != nil {
		return InspectionOutcome{Action: "ALLOW", MutatedBody: raw}, err
	}
	outcome.UsedFallback = usedFallback

	type replacement struct {
		start, end int
		encoded    []byte
	}
	var replacements []replacement

	flushEntities := func() {
		outcome.Entities = outcome.Entities[:0]
		for et := range entitySet {
			outcome.Entities = append(outcome.Entities, et)
		}
		sort.Strings(outcome.Entities)
	}

	for i, leaf := range leaves {
		matches := matchesByLeaf[i]
		if len(matches) == 0 {
			continue
		}
		for _, m := range matches {
			entitySet[m.EntityType] = struct{}{}
		}
		if blockCards {
			for _, m := range matches {
				if m.EntityType == "CREDIT_CARD" {
					outcome.Action = "BLOCK"
					dlpBlockedTotal.WithLabelValues(m.EntityType).Inc()
					flushEntities()
					outcome.MutatedBody = raw
					return outcome, nil
				}
			}
		}
		masked := redactString(leaf.value, matches)
		if masked == leaf.value {
			continue
		}
		outcome.Action = "MASK"
		for _, m := range matches {
			dlpMaskedTotal.WithLabelValues(m.EntityType).Inc()
		}
		replacements = append(replacements, replacement{
			start:   leaf.start,
			end:     leaf.end,
			encoded: encodeJSONString(masked),
		})
	}

	flushEntities()

	if len(replacements) == 0 {
		outcome.MutatedBody = raw
		return outcome, nil
	}

	mutated := make([]byte, len(raw))
	copy(mutated, raw)
	// С конца в начало: смещения более ранних замен остаются валидными.
	for i := len(replacements) - 1; i >= 0; i-- {
		r := replacements[i]
		mutated = append(mutated[:r.start], append(r.encoded, mutated[r.end:]...)...)
	}
	outcome.MutatedBody = mutated
	return outcome, nil
}

// analyzeLeaves группирует непустые листья по языку, отправляет каждую группу
// одним запросом и раскладывает полученные совпадения обратно по листьям.
// Совпадения, пересекающие границу двух листьев, отбрасываются: они означают,
// что Presidio «склеил» сущность из разных полей.
//
// Группы обрабатываются параллельно: язык определяет модель spaCy, поэтому
// склеить ru и en в один запрос нельзя, а последовательный обход суммировал бы
// задержки. Для смешанных документов это удваивало p99.
func analyzeLeaves(ctx context.Context, leaves []stringLeaf, analyzer *PresidioClient) ([][]EntityMatch, bool, error) {
	matchesByLeaf := make([][]EntityMatch, len(leaves))
	if len(leaves) == 0 {
		return matchesByLeaf, false, nil
	}

	byLang := map[string][]int{}
	for i, leaf := range leaves {
		if leaf.value == "" {
			continue
		}
		lang := detectLanguage(leaf.value)
		byLang[lang] = append(byLang[lang], i)
	}
	if len(byLang) == 0 {
		return matchesByLeaf, false, nil
	}

	langs := make([]string, 0, len(byLang))
	for lang := range byLang {
		langs = append(langs, lang)
	}
	sort.Strings(langs)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		fallback bool
		firstErr error
	)

	for _, lang := range langs {
		concat, entries := buildBatch(leaves, byLang[lang])

		wg.Add(1)
		go func(lang string, concat string, entries []batchEntry) {
			defer wg.Done()

			matches, fb, err := analyzer.AnalyzeLang(ctx, lang, concat)

			mu.Lock()
			defer mu.Unlock()
			if fb {
				fallback = true
			}
			if err != nil && len(matches) == 0 && firstErr == nil {
				firstErr = err
			}
			for _, m := range matches {
				for _, e := range entries {
					if m.Start >= e.runeStart && m.End <= e.runeEnd && m.Start < m.End {
						matchesByLeaf[e.leafIdx] = append(matchesByLeaf[e.leafIdx], EntityMatch{
							EntityType: m.EntityType,
							Start:      m.Start - e.runeStart,
							End:        m.End - e.runeStart,
							Score:      m.Score,
						})
						break
					}
				}
			}
		}(lang, concat, entries)
	}

	wg.Wait()
	return matchesByLeaf, fallback, firstErr
}

// buildBatch склеивает выбранные листья через разделитель и возвращает текст
// вместе с рунными границами каждого листа внутри этого текста.
func buildBatch(leaves []stringLeaf, idxs []int) (string, []batchEntry) {
	var sb strings.Builder
	entries := make([]batchEntry, 0, len(idxs))
	runePos := 0
	for n, i := range idxs {
		if n > 0 {
			sb.WriteString(batchSeparator)
			runePos += utf8.RuneCountInString(batchSeparator)
		}
		value := leaves[i].value
		entries = append(entries, batchEntry{
			leafIdx:   i,
			runeStart: runePos,
			runeEnd:   runePos + utf8.RuneCountInString(value),
		})
		sb.WriteString(value)
		runePos += utf8.RuneCountInString(value)
	}
	return sb.String(), entries
}

// collectStringLeaves разбирает документ потоком токенов и возвращает строковые
// значения вместе с их смещениями. Ключи объектов в результат не попадают.
func collectStringLeaves(raw []byte) ([]stringLeaf, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var stack []jsonFrame
	var leaves []stringLeaf
	var prevEnd int64

	// finishValue сообщает стеку, что очередное значение целиком прочитано:
	// следующая строка в объекте — снова ключ.
	finishValue := func() {
		if len(stack) > 0 && stack[len(stack)-1].isObject {
			stack[len(stack)-1].expectKey = true
		}
	}

	for {
		before := prevEnd
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		end := dec.InputOffset()
		prevEnd = end

		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{':
				stack = append(stack, jsonFrame{isObject: true, expectKey: true})
			case '[':
				stack = append(stack, jsonFrame{})
			default: // '}' или ']'
				if len(stack) == 0 {
					return nil, fmt.Errorf("unbalanced JSON at offset %d", end)
				}
				stack = stack[:len(stack)-1]
				finishValue()
			}
		case string:
			if len(stack) > 0 && stack[len(stack)-1].isObject && stack[len(stack)-1].expectKey {
				stack[len(stack)-1].expectKey = false
				continue
			}
			start := nextQuote(raw, before)
			if start < 0 || int64(start) >= end {
				return nil, fmt.Errorf("cannot locate string literal before offset %d", end)
			}
			leaves = append(leaves, stringLeaf{start: start, end: int(end), value: t})
			finishValue()
		default:
			finishValue()
		}
	}

	if len(stack) != 0 {
		return nil, fmt.Errorf("unbalanced JSON: %d unclosed container(s)", len(stack))
	}

	return leaves, nil
}

// nextQuote ищет открывающую кавычку токена: между концом предыдущего токена и
// началом строки в JSON допустимы только пробельные символы.
func nextQuote(raw []byte, from int64) int {
	for i := int(from); i < len(raw); i++ {
		if raw[i] == '"' {
			return i
		}
	}
	return -1
}

// encodeJSONString сериализует строку в JSON-литерал с корректным экранированием,
// но без HTML-экранирования: SetEscapeHTML(false) оставляет "<", ">" и "&" как есть,
// иначе теги вида <EMAIL_ADDRESS> раздували бы тело до \u003cEMAIL_ADDRESS\u003e.
func encodeJSONString(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return nil
	}
	b := buf.Bytes()
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	return b
}

func redactString(s string, matches []EntityMatch) string {
	runes := []rune(s)
	// Сортируем спаны с конца, чтобы индексы не смещались при замене
	sorted := make([]EntityMatch, len(matches))
	copy(sorted, matches)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start > sorted[j].Start })

	lastStart := len(runes) + 1
	for _, m := range sorted {
		if m.Start < 0 || m.End > len(runes) || m.Start >= m.End || m.End > lastStart {
			continue
		}
		tag := []rune(fmt.Sprintf("<%s>", m.EntityType))
		runes = append(runes[:m.Start], append(tag, runes[m.End:]...)...)
		lastStart = m.Start
	}
	return string(runes)
}
