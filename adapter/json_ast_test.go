// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// deadClient указывает на закрытый порт: соединение отклоняется мгновенно,
// поэтому Analyze гарантированно уходит в локальный re2 fallback.
func deadClient() *PresidioClient {
	return NewPresidioClient("http://127.0.0.1:1", 38*time.Millisecond)
}

// stubPresidio поднимает httptest-заглушку Analyze API.
func stubPresidio(t *testing.T, delay time.Duration, fn func(text string) []EntityMatch) *PresidioClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req analyzeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad analyze request: %v", err)
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fn(req.Text))
	}))
	t.Cleanup(srv.Close)
	return NewPresidioClient(srv.URL, 38*time.Millisecond)
}

func decodeField(t *testing.T, body []byte, key string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("mutated body is not valid JSON (%v): %s", err, body)
	}
	s, ok := m[key].(string)
	if !ok {
		t.Fatalf("field %q is not a string in %s", key, body)
	}
	return s
}

func TestInspectAndMutateJSON_BlockCreditCard(t *testing.T) {
	raw := []byte(`{"message":"pay with 4276380012345679"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "BLOCK" {
		t.Errorf("Action = %q, want BLOCK", out.Action)
	}
	if !out.UsedFallback {
		t.Error("UsedFallback = false, want true (Presidio недоступен)")
	}
	if len(out.Entities) != 1 || out.Entities[0] != "CREDIT_CARD" {
		t.Errorf("Entities = %v, want [CREDIT_CARD]", out.Entities)
	}
}

func TestInspectAndMutateJSON_CardAllowedOnResponseSide(t *testing.T) {
	raw := []byte(`{"pan":"4276380012345679"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "MASK" {
		t.Errorf("Action = %q, want MASK (blockCards=false на стороне ответа)", out.Action)
	}
	if got := decodeField(t, out.MutatedBody, "pan"); got != "<CREDIT_CARD>" {
		t.Errorf("pan = %q, want <CREDIT_CARD>", got)
	}
}

func TestInspectAndMutateJSON_MaskEmail(t *testing.T) {
	raw := []byte(`{"email":"user@example.com","name":"plain"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "MASK" {
		t.Errorf("Action = %q, want MASK", out.Action)
	}
	if got := decodeField(t, out.MutatedBody, "email"); got != "<EMAIL_ADDRESS>" {
		t.Errorf("email = %q, want <EMAIL_ADDRESS>", got)
	}
	if got := decodeField(t, out.MutatedBody, "name"); got != "plain" {
		t.Errorf("name = %q, want plain (чистое поле не меняется)", got)
	}
	if len(out.MutatedBody) == len(raw) {
		t.Error("длина тела не изменилась после маскирования")
	}
}

func TestInspectAndMutateJSON_EscapingRoundTrip(t *testing.T) {
	raw := []byte(`{"note":"he said \"hi\" \\ C:\\tmp\nmail ivan@bank.ru"}`)
	want := "he said \"hi\" \\ C:\\tmp\nmail <EMAIL_ADDRESS>"

	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "MASK" {
		t.Fatalf("Action = %q, want MASK", out.Action)
	}
	if got := decodeField(t, out.MutatedBody, "note"); got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
	if !strings.Contains(string(out.MutatedBody), `\"hi\"`) {
		t.Errorf("в сериализованном теле потеряно экранирование кавычек: %s", out.MutatedBody)
	}
}

func TestInspectAndMutateJSON_CyrillicSpans(t *testing.T) {
	raw := []byte(`{"text":"Иван Петров, карта 4276380012345679"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "BLOCK" {
		t.Fatalf("Action = %q, want BLOCK", out.Action)
	}
}

func TestInspectAndMutateJSON_NestedArraysAndObjects(t *testing.T) {
	raw := []byte(`{"a":{"b":["clean","mail me at a@b.co"],"c":{"d":"card 4276380012345679"}}}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "MASK" {
		t.Fatalf("Action = %q, want MASK", out.Action)
	}

	var parsed struct {
		A struct {
			B []string `json:"b"`
			C struct {
				D string `json:"d"`
			} `json:"c"`
		} `json:"a"`
	}
	if err := json.Unmarshal(out.MutatedBody, &parsed); err != nil {
		t.Fatalf("mutated body is not valid JSON (%v): %s", err, out.MutatedBody)
	}
	if parsed.A.B[0] != "clean" {
		t.Errorf("a.b[0] = %q, want clean", parsed.A.B[0])
	}
	if parsed.A.B[1] != "mail me at <EMAIL_ADDRESS>" {
		t.Errorf("a.b[1] = %q, want %q", parsed.A.B[1], "mail me at <EMAIL_ADDRESS>")
	}
	if parsed.A.C.D != "card <CREDIT_CARD>" {
		t.Errorf("a.c.d = %q, want %q", parsed.A.C.D, "card <CREDIT_CARD>")
	}
	if len(out.Entities) != 2 {
		t.Errorf("Entities = %v, want два типа сущностей", out.Entities)
	}
}

func TestInspectAndMutateJSON_NonStringLeavesUntouched(t *testing.T) {
	raw := []byte(`{"amount":4276380012345679,"flag":true,"nil":null,"obj":{}}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "ALLOW" {
		t.Errorf("Action = %q, want ALLOW (анализируются только строковые листья)", out.Action)
	}
	if string(out.MutatedBody) != string(raw) {
		t.Errorf("MutatedBody = %s, want исходное тело %s без пересериализации", out.MutatedBody, raw)
	}
}

func TestInspectAndMutateJSON_InvalidJSON(t *testing.T) {
	raw := []byte(`{"broken":`)
	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err == nil {
		t.Fatal("expected parse error, got nil")
	}
	if out.Action != "ALLOW" {
		t.Errorf("Action = %q, want ALLOW", out.Action)
	}
	if string(out.MutatedBody) != string(raw) {
		t.Errorf("MutatedBody = %s, want исходное тело без изменений", out.MutatedBody)
	}
}

func TestInspectAndMutateJSON_PresidioHappyPath(t *testing.T) {
	client := stubPresidio(t, 0, func(text string) []EntityMatch {
		if strings.Contains(text, "Иван Петров") {
			return []EntityMatch{{EntityType: "PERSON", Start: 0, End: 11, Score: 0.92}}
		}
		return nil
	})

	raw := []byte(`{"fio":"Иван Петров"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, client, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.UsedFallback {
		t.Error("UsedFallback = true, want false (Presidio ответил)")
	}
	if out.Action != "MASK" {
		t.Errorf("Action = %q, want MASK", out.Action)
	}
	if got := decodeField(t, out.MutatedBody, "fio"); got != "<PERSON>" {
		t.Errorf("fio = %q, want <PERSON>", got)
	}
}

func TestInspectAndMutateJSON_PresidioTimeoutFallsBack(t *testing.T) {
	// Задержка заглушки заведомо больше жёсткого таймаута клиента (38ms).
	client := stubPresidio(t, 500*time.Millisecond, func(string) []EntityMatch { return nil })

	raw := []byte(`{"email":"user@example.com"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, client, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !out.UsedFallback {
		t.Error("UsedFallback = false, want true после таймаута Presidio")
	}
	if out.Action != "MASK" {
		t.Errorf("Action = %q, want MASK (fallback обязан отработать)", out.Action)
	}
	if got := decodeField(t, out.MutatedBody, "email"); got != "<EMAIL_ADDRESS>" {
		t.Errorf("email = %q, want <EMAIL_ADDRESS>", got)
	}
}

func TestInspectAndMutateJSON_PresidioErrorFallsBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	client := NewPresidioClient(srv.URL, 38*time.Millisecond)

	raw := []byte(`{"email":"user@example.com"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, client, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !out.UsedFallback || out.Action != "MASK" {
		t.Errorf("UsedFallback=%v Action=%q, want true/MASK", out.UsedFallback, out.Action)
	}
}

func TestInspectAndMutateJSON_EmptyStringsSkipped(t *testing.T) {
	client := stubPresidio(t, 0, func(string) []EntityMatch {
		t.Error("Analyze не должен вызываться для пустых строк")
		return nil
	})
	raw := []byte(`{"a":"","b":{"c":""}}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, client, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "ALLOW" {
		t.Errorf("Action = %q, want ALLOW", out.Action)
	}
}

func TestRedactString_OverlappingAndAdjacentSpans(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		matches []EntityMatch
		want    string
	}{
		{
			name:  "single span",
			input: "mail a@b.co",
			matches: []EntityMatch{
				{EntityType: "EMAIL_ADDRESS", Start: 5, End: 11},
			},
			want: "mail <EMAIL_ADDRESS>",
		},
		{
			name:  "two spans applied back to front",
			input: "a@b.co and 4276380012345679",
			matches: []EntityMatch{
				{EntityType: "EMAIL_ADDRESS", Start: 0, End: 6},
				{EntityType: "CREDIT_CARD", Start: 11, End: 27},
			},
			want: "<EMAIL_ADDRESS> and <CREDIT_CARD>",
		},
		{
			name:  "overlapping span is skipped",
			input: "abcdef",
			matches: []EntityMatch{
				{EntityType: "X", Start: 0, End: 4},
				{EntityType: "Y", Start: 2, End: 6},
			},
			// Спаны применяются с конца, поэтому побеждает Y (Start=2);
			// перекрывающий его X отбрасывается, чтобы не резать уже подставленный тег.
			want: "ab<Y>",
		},
		{
			name:  "out of range span is skipped",
			input: "abc",
			matches: []EntityMatch{
				{EntityType: "X", Start: 1, End: 99},
			},
			want: "abc",
		},
		{
			name:  "cyrillic offsets are rune based",
			input: "Иван a@b.co",
			matches: []EntityMatch{
				{EntityType: "EMAIL_ADDRESS", Start: 5, End: 11},
			},
			want: "Иван <EMAIL_ADDRESS>",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := redactString(tt.input, tt.matches); got != tt.want {
				t.Errorf("redactString() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDetectLanguage(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"Иван Петров", "ru"},
		{"John Smith", "en"},
		{"mixed Текст text", "ru"},
		{"4276380012345679", "en"},
		{"", "en"},
	}
	for _, tt := range tests {
		if got := detectLanguage(tt.input); got != tt.want {
			t.Errorf("detectLanguage(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

// Прокси обязан быть прозрачным: всё, что не является замаскированным PII,
// сохраняется байт в байт.
func TestInspectAndMutateJSON_PreservesDocumentShape(t *testing.T) {
	raw := []byte(`{
  "zeta": 1,
  "email": "ivan@bank.ru",
  "alpha": [10, 20],
  "big": 12345678901234567890,
  "precise": 1.100,
  "html": "<b>&</b>"
}`)
	want := `{
  "zeta": 1,
  "email": "<EMAIL_ADDRESS>",
  "alpha": [10, 20],
  "big": 12345678901234567890,
  "precise": 1.100,
  "html": "<b>&</b>"
}`

	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "MASK" {
		t.Fatalf("Action = %q, want MASK", out.Action)
	}
	if string(out.MutatedBody) != want {
		t.Errorf("тело изменено не минимально:\n got: %s\nwant: %s", out.MutatedBody, want)
	}
}

func TestInspectAndMutateJSON_PreservesKeyOrder(t *testing.T) {
	raw := []byte(`{"zebra":"clean","email":"a@b.co","apple":"clean"}`)
	want := `{"zebra":"clean","email":"<EMAIL_ADDRESS>","apple":"clean"}`

	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(out.MutatedBody) != want {
		t.Errorf("порядок ключей нарушен:\n got: %s\nwant: %s", out.MutatedBody, want)
	}
}

func TestInspectAndMutateJSON_NoHTMLEscaping(t *testing.T) {
	raw := []byte(`{"email":"a@b.co","note":"<tag> & more"}`)

	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	body := string(out.MutatedBody)
	if !strings.Contains(body, "<EMAIL_ADDRESS>") {
		t.Errorf("тег маскирования HTML-экранирован: %s", body)
	}
	if strings.Contains(body, `\u003c`) || strings.Contains(body, `\u0026`) {
		t.Errorf("в теле появились \\u003c/\\u0026-последовательности: %s", body)
	}
	if !strings.Contains(body, `"<tag> & more"`) {
		t.Errorf("незатронутое поле переэкранировано: %s", body)
	}
}

func TestInspectAndMutateJSON_TopLevelStringDocument(t *testing.T) {
	raw := []byte(`"пишите на ivan@bank.ru"`)
	want := `"пишите на <EMAIL_ADDRESS>"`

	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(out.MutatedBody) != want {
		t.Errorf("got %s, want %s", out.MutatedBody, want)
	}
}

func TestInspectAndMutateJSON_BlockKeepsBodyUnmutated(t *testing.T) {
	raw := []byte(`{"a":"clean","card":"4276380012345679","b":"ivan@bank.ru"}`)

	out, err := InspectAndMutateJSON(context.Background(), raw, deadClient(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "BLOCK" {
		t.Fatalf("Action = %q, want BLOCK", out.Action)
	}
	if string(out.MutatedBody) != string(raw) {
		t.Errorf("при BLOCK тело не должно меняться: %s", out.MutatedBody)
	}
}

func TestCollectStringLeaves_SkipsObjectKeys(t *testing.T) {
	raw := []byte(`{"a":"1","b":{"c":"2"},"d":["3","4"]}`)

	leaves, err := collectStringLeaves(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []string{"1", "2", "3", "4"}
	if len(leaves) != len(want) {
		t.Fatalf("собрано %d листьев %+v, want %d (%v) — ключи объектов не должны попадать в выборку",
			len(leaves), leaves, len(want), want)
	}
	for i, l := range leaves {
		if l.value != want[i] {
			t.Errorf("leaf[%d].value = %q, want %q", i, l.value, want[i])
		}
		// Границы обязаны указывать ровно на JSON-литерал вместе с кавычками.
		literal := string(raw[l.start:l.end])
		if literal != `"`+want[i]+`"` {
			t.Errorf("leaf[%d] span [%d,%d) = %s, want %q", i, l.start, l.end, literal, `"`+want[i]+`"`)
		}
	}
}

func TestCollectStringLeaves_RejectsInvalidJSON(t *testing.T) {
	tests := []string{
		`{"a":}`,
		`{"a":1,`,
		`[1,2`,
		`not json`,
		`{"a":"unterminated`,
	}
	for _, raw := range tests {
		if _, err := collectStringLeaves([]byte(raw)); err == nil {
			t.Errorf("collectStringLeaves(%q) = nil error, want ошибка разбора", raw)
		}
	}
}

func TestEncodeJSONString_Escaping(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{`plain`, `"plain"`},
		{`<tag> & more`, `"<tag> & more"`},
		{`quote " and \ slash`, `"quote \" and \\ slash"`},
		{"tab\tnl\n", `"tab\tnl\n"`},
		{`<EMAIL_ADDRESS>`, `"<EMAIL_ADDRESS>"`},
		{`кириллица`, `"кириллица"`},
	}
	for _, tt := range tests {
		if got := string(encodeJSONString(tt.in)); got != tt.want {
			t.Errorf("encodeJSONString(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

// emailStub возвращает заглушку Presidio, которая находит email в присланном
// тексте и отдаёт совпадения в рунных смещениях — как настоящий Analyze API.
func emailStub(t *testing.T, calls *int32) *httptest.Server {
	t.Helper()
	re := regexp.MustCompile(`[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		var req analyzeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad analyze request: %v", err)
		}
		out := []EntityMatch{}
		for _, loc := range re.FindAllStringIndex(req.Text, -1) {
			out = append(out, EntityMatch{
				EntityType: "EMAIL_ADDRESS",
				Start:      utf8.RuneCountInString(req.Text[:loc[0]]),
				End:        utf8.RuneCountInString(req.Text[:loc[1]]),
				Score:      1.0,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Все листья одного языка обязаны уходить ОДНИМ запросом: последовательный
// обход по полю на запрос исчерпывал дедлайн 52ms уже на четырёх полях.
func TestInspectAndMutateJSON_BatchesLeavesIntoSingleCall(t *testing.T) {
	var calls int32
	srv := emailStub(t, &calls)
	client := NewPresidioClient(srv.URL, 38*time.Millisecond)

	raw := []byte(`{"a":"mail to ivan@bank.ru","b":"clean value","c":"and petr@mail.ru too","d":"also clean"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, client, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Errorf("Presidio вызван %d раз, want 1 (батчинг не сработал)", n)
	}
	if out.Action != "MASK" {
		t.Errorf("Action = %q, want MASK", out.Action)
	}

	want := `{"a":"mail to <EMAIL_ADDRESS>","b":"clean value","c":"and <EMAIL_ADDRESS> too","d":"also clean"}`
	if string(out.MutatedBody) != want {
		t.Errorf("смещения совпадений разметились неверно:\n got: %s\nwant: %s", out.MutatedBody, want)
	}
}

// Разные языки требуют разных NLP-моделей, поэтому групп не больше числа языков.
func TestInspectAndMutateJSON_GroupsByLanguage(t *testing.T) {
	var calls int32
	var langs []string
	var mu sync.Mutex
	re := regexp.MustCompile(`[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		var req analyzeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad analyze request: %v", err)
		}
		mu.Lock()
		langs = append(langs, req.Language)
		mu.Unlock()
		out := []EntityMatch{}
		for _, loc := range re.FindAllStringIndex(req.Text, -1) {
			out = append(out, EntityMatch{
				EntityType: "EMAIL_ADDRESS",
				Start:      utf8.RuneCountInString(req.Text[:loc[0]]),
				End:        utf8.RuneCountInString(req.Text[:loc[1]]),
				Score:      1.0,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	client := NewPresidioClient(srv.URL, 38*time.Millisecond)

	raw := []byte(`{"ru1":"почта ivan@bank.ru","ru2":"ещё petr@bank.ru","en1":"mail john@example.com","num":"42"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, client, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n := atomic.LoadInt32(&calls); n != 2 {
		t.Errorf("Presidio вызван %d раз, want 2 (одна группа на язык)", n)
	}
	mu.Lock()
	gotLangs := append([]string(nil), langs...)
	mu.Unlock()
	sort.Strings(gotLangs)
	if !reflect.DeepEqual(gotLangs, []string{"en", "ru"}) {
		t.Errorf("языки запросов = %v, want [en ru]", gotLangs)
	}

	want := `{"ru1":"почта <EMAIL_ADDRESS>","ru2":"ещё <EMAIL_ADDRESS>","en1":"mail <EMAIL_ADDRESS>","num":"42"}`
	if string(out.MutatedBody) != want {
		t.Errorf("\n got: %s\nwant: %s", out.MutatedBody, want)
	}
}

// Совпадение, пересекающее границу двух листьев, — артефакт склейки.
// Оно обязано отбрасываться, а не резать соседние поля.
func TestInspectAndMutateJSON_CrossLeafMatchIsDropped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Намеренно возвращаем спан через весь склеенный текст, включая разделитель.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"entity_type":"EMAIL_ADDRESS","start":0,"end":99,"score":1.0}]`))
	}))
	t.Cleanup(srv.Close)
	client := NewPresidioClient(srv.URL, 38*time.Millisecond)

	raw := []byte(`{"a":"first","b":"second"}`)
	out, err := InspectAndMutateJSON(context.Background(), raw, client, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Action != "ALLOW" {
		t.Errorf("Action = %q, want ALLOW", out.Action)
	}
	if string(out.MutatedBody) != string(raw) {
		t.Errorf("тело изменено межлистовым совпадением: %s", out.MutatedBody)
	}
}

func TestBuildBatch_OffsetsAreRuneBased(t *testing.T) {
	leaves := []stringLeaf{
		{value: "Иван"},   // 0..4
		{value: "a@b.co"}, // 5..11
		{value: "чисто"},  // 12..17
	}
	concat, entries := buildBatch(leaves, []int{0, 1, 2})
	if concat != "Иван\na@b.co\nчисто" {
		t.Fatalf("concat = %q", concat)
	}
	want := [][2]int{{0, 4}, {5, 11}, {12, 17}}
	runes := []rune(concat)
	for i, e := range entries {
		if e.runeStart != want[i][0] || e.runeEnd != want[i][1] {
			t.Errorf("entry[%d] = [%d,%d), want [%d,%d)", i, e.runeStart, e.runeEnd, want[i][0], want[i][1])
		}
		if got := string(runes[e.runeStart:e.runeEnd]); got != leaves[i].value {
			t.Errorf("entry[%d] извлёк %q, want %q", i, got, leaves[i].value)
		}
	}
}
