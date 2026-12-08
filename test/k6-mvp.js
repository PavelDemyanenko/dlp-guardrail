// Нагрузочный тест: 100 RPS, 30 секунд,
// POST /api/echo с email, целевой порог p99 < 100ms.
//
// Запуск через Envoy Gateway:
//   k6 run test/k6-mvp.js                                   # если demo.local резолвится
//   k6 run -e BASE_URL=http://127.0.0.1:10080 test/k6-mvp.js # через port-forward шлюза
//
// Заголовок Host обязателен: HTTPRoute сматчен на hostname demo.local, поэтому
// при обращении по IP порт-форварда его нужно подменять.
import http from 'k6/http';
import { check } from 'k6';
import { Counter, Trend } from 'k6/metrics';

const BASE_URL = __ENV.BASE_URL || 'http://demo.local';
const HOST_HEADER = __ENV.HOST_HEADER || 'demo.local';
const RATE = Number(__ENV.RATE || 100);
const DURATION = __ENV.DURATION || '30s';

export const options = {
  scenarios: {
    constant_load: {
      executor: 'constant-arrival-rate',
      rate: RATE,
      timeUnit: '1s',
      duration: DURATION,
      preAllocatedVUs: 50,
      maxVUs: 200,
    },
  },
  thresholds: {
    // SLO: http_req_duration p(99) < 100ms.
    http_req_duration: ['p(99)<100'],
    http_req_failed: ['rate<0.01'],
    checks: ['rate>0.99'],
  },
  // k6 по умолчанию кладёт в values только p(90)/p(95). Без явного перечня
  // handleSummary не найдёт p(50)/p(99) и уйдёт в защитный ранний выход.
  summaryTrendStats: ['avg', 'min', 'med', 'max', 'p(50)', 'p(90)', 'p(95)', 'p(99)'],
};

const dlpLatency = new Trend('dlp_reported_latency_ms', false);
const maskedHits = new Counter('dlp_masked_responses');

// Тело намеренно без номера карты: карта привела бы к BLOCK/422, а бенчмарк
// измеряет штатный путь MASK. Email и ФИО дают реальную работу для Presidio.
const payload = JSON.stringify({
  user: 'Иван Петров',
  email: 'ivan.petrov@example.ru',
  action: 'checkout',
});

const headers = { 'Content-Type': 'application/json' };
if (HOST_HEADER) {
  headers['Host'] = HOST_HEADER;
}

export default function () {
  const res = http.post(`${BASE_URL}/api/echo`, payload, { headers, timeout: '10s' });

  const masked = check(res, {
    'status is 200': (r) => r.status === 200,
    'email is masked': (r) => containsMaskedEmail(r.body),
    'no raw email leaked': (r) => !containsRawEmail(r.body),
  });

  if (masked) maskedHits.add(1);
  if (res.status === 200) dlpLatency.add(res.timings.duration);
}

// Тег маскирования может прийти как литералом <EMAIL_ADDRESS>, так и в
// JSON-экранированном виде \u003cEMAIL_ADDRESS\u003e, если отдающее приложение
// сериализует ответ штатным json.Encoder с HTML-экранированием. Проверяем оба
// представления, чтобы тест не зависел от способа сериализации demo-app.
function containsMaskedEmail(body) {
  if (typeof body !== 'string') return false;
  if (body.includes('<EMAIL_ADDRESS>')) return true;
  if (body.includes('\\u003cEMAIL_ADDRESS\\u003e')) return true;
  try {
    const parsed = JSON.parse(body);
    if (typeof parsed.received === 'string') {
      return parsed.received.includes('<EMAIL_ADDRESS>');
    }
  } catch {
    // тело не JSON — других вариантов нет
  }
  return false;
}

function containsRawEmail(body) {
  return typeof body === 'string' && body.includes('ivan.petrov@example.ru');
}

export function handleSummary(data) {
  // handleSummary выполняется и в воркерах без накопленных метрик — защитный выход.
  const dur = data.metrics && data.metrics.http_req_duration;
  const p = dur && dur.values;
  if (!p || p['p(99)'] === undefined) {
    return {};
  }
  const failed = data.metrics.http_req_failed ? data.metrics.http_req_failed.values.rate : 0;
  const checks = data.metrics.checks ? data.metrics.checks.values.rate : 1;
  const reqs = data.metrics.http_reqs ? data.metrics.http_reqs.values.count : 0;
  const masked = data.metrics.dlp_masked_responses ? data.metrics.dlp_masked_responses.values.count : 0;
  const line = [
    '',
    '=== Результат бенчмарка ===',
    `  RPS заданный:      ${RATE}`,
    `  Длительность:      ${DURATION}`,
    `  Запросов:          ${reqs}`,
    `  p50:               ${p['p(50)'].toFixed(1)} ms`,
    `  p95:               ${p['p(95)'].toFixed(1)} ms`,
    `  p99:               ${p['p(99)'].toFixed(1)} ms  (порог < 100 ms)`,
    `  max:               ${p.max.toFixed(1)} ms`,
    `  Ошибок:            ${(failed * 100).toFixed(2)}%`,
    `  Проверок пройдено: ${(checks * 100).toFixed(2)}%`,
    `  Ответов с маской:  ${masked}`,
    `  Вердикт p99:       ${p['p(99)'] < 100 ? 'ПРОЙДЕН' : 'ПРОВАЛЕН'}`,
    '',
  ].join('\n');

  return {
    stdout: line,
    'test/k6-summary.json': JSON.stringify(data, null, 2),
  };
}
