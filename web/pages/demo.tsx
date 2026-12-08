// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
import React, { useCallback, useEffect, useState } from 'react';

type ActionType = 'BLOCK' | 'MASK' | 'ALLOW';

interface InspectResult {
  action: ActionType;
  status: number;
  original: string;
  masked: string;
  entities: string[];
  latency_ms: number;
}

// Токены тёмной темы
const T = {
  pageBg: '#0B0F19',
  cardBg: '#111827',
  border: '#1F2937',
  text: '#F3F4F6',
  muted: '#9CA3AF',
  allow: '#00A86B',
  allowBg: 'rgba(0, 168, 107, 0.15)',
  block: '#D32F2F',
  blockBg: 'rgba(211, 47, 47, 0.25)',
  mask: '#F59E0B',
  maskBg: 'rgba(245, 158, 11, 0.22)',
} as const;

const UI_FONT = 'Inter, "Golos Text", system-ui, -apple-system, sans-serif';
const MONO_FONT =
  '"JetBrains Mono", "Fira Code", ui-monospace, SFMono-Regular, Menlo, monospace';

// Тестовый номер обязан проходить проверку Луна: и Presidio, и re2 fallback
// отбрасывают номера с невалидной контрольной суммой.
const TEST_CARD = '4276380012345679';

const PRESETS: Record<'card' | 'email' | 'clean', string> = {
  card: JSON.stringify(
    { customer: 'Иван Петров', comment: `Оплата картой ${TEST_CARD}` },
    null,
    2,
  ),
  email: JSON.stringify(
    { customer: 'Иван Петров', email: 'ivan.petrov@example.ru', note: 'Отправить чек' },
    null,
    2,
  ),
  clean: JSON.stringify({ order_id: 'ORD-90412', status: 'paid', items: 3 }, null, 2),
};

// Не глобальные: test() на /g-регулярке запоминает lastIndex между вызовами.
const SPLIT_RE =
  /(\b(?:\d[ -]*?){13,19}\b|[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,})/g;
const CARD_RE = /^\b(?:\d[ -]*?){13,19}\b$/;
const EMAIL_RE = /^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$/;

// Подсветка обязана совпадать с поведением бэкенда: и Presidio, и re2 fallback
// отбрасывают номера с неверной контрольной цифрой, поэтому красным выделяем
// только Luhn-валидные последовательности.
function luhnValid(raw: string): boolean {
  const digits = raw.replace(/\D/g, '');
  if (digits.length < 13 || digits.length > 19) return false;
  let sum = 0;
  let alt = false;
  for (let i = digits.length - 1; i >= 0; i--) {
    let d = digits.charCodeAt(i) - 48;
    if (alt) {
      d *= 2;
      if (d > 9) d -= 9;
    }
    sum += d;
    alt = !alt;
  }
  return sum % 10 === 0;
}

function highlightPII(text: string): React.ReactNode[] {
  return text.split(SPLIT_RE).map((part, idx) => {
    if (!part) return null;
    if (EMAIL_RE.test(part)) {
      return (
        <mark key={idx} title="EMAIL_ADDRESS" style={markEmail}>
          {part}
        </mark>
      );
    }
    if (CARD_RE.test(part) && luhnValid(part)) {
      return (
        <mark key={idx} title="CREDIT_CARD" style={markCard}>
          {part}
        </mark>
      );
    }
    return <span key={idx}>{part}</span>;
  });
}

const ACTION_STYLE: Record<ActionType, { bg: string; fg: string; border: string }> = {
  BLOCK: { bg: T.blockBg, fg: '#F87171', border: T.block },
  MASK: { bg: T.maskBg, fg: '#FBBF24', border: T.mask },
  ALLOW: { bg: T.allowBg, fg: '#34D399', border: T.allow },
};

const ACTION_HINT: Record<ActionType, string> = {
  BLOCK: 'запрос отклонён до приложения',
  MASK: 'PII замаскирован в теле',
  ALLOW: 'PII не обнаружен',
};

export default function DemoPage() {
  const [input, setInput] = useState<string>(PRESETS.card);
  const [result, setResult] = useState<InspectResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [proxyState, setProxyState] = useState<'checking' | 'online' | 'offline'>('checking');

  useEffect(() => {
    let cancelled = false;
    fetch('/api/demo-proxy')
      .then((r) => r.json())
      .then((data) => {
        if (cancelled) return;
        setProxyState(data && !data._notice ? 'online' : 'offline');
        if (data && typeof data === 'object' && !data._notice) {
          setInput(JSON.stringify(data, null, 2));
        }
      })
      .catch(() => !cancelled && setProxyState('offline'));
    return () => {
      cancelled = true;
    };
  }, []);

  const handleInspect = useCallback(async () => {
    setError(null);
    try {
      JSON.parse(input);
    } catch {
      setResult(null);
      setError('Невалидный JSON. Проверьте синтаксис перед отправкой.');
      return;
    }

    setLoading(true);
    try {
      const res = await fetch('/api/demo-proxy', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: input,
      });
      const data = await res.json();
      if (!res.ok) {
        setResult(null);
        setError(data?.error ? `${data.error}${data.hint ? ` — ${data.hint}` : ''}` : 'Ошибка прокси');
      } else {
        setResult(data as InspectResult);
      }
    } catch {
      setResult(null);
      setError('Сетевая ошибка при обращении к /api/demo-proxy');
    } finally {
      setLoading(false);
    }
  }, [input]);

  const badge = result ? ACTION_STYLE[result.action] : null;

  return (
    <main style={pageStyle}>
      <header style={headerStyle}>
        <div style={{ minWidth: 0 }}>
          <h1 style={titleStyle}>DLP Guardrail for Kubernetes</h1>
          <p style={subtitleStyle}>
            Envoy ext_proc → Go Guardrail Adapter → Presidio Analyzer
          </p>
        </div>
        <div style={headerRightStyle}>
          <span style={proxyBadgeStyle(proxyState)} title="Состояние серверного прокси /api/demo-proxy">
            <span style={dotStyle(proxyState)} />
            прокси:{' '}
            {proxyState === 'checking'
              ? 'проверка'
              : proxyState === 'online'
                ? 'подключён'
                : 'недоступен'}
          </span>
          <div style={presetRowStyle}>
            <button type="button" onClick={() => setInput(PRESETS.card)} style={presetBtnStyle}>
              Карта → BLOCK
            </button>
            <button type="button" onClick={() => setInput(PRESETS.email)} style={presetBtnStyle}>
              Email → MASK
            </button>
            <button type="button" onClick={() => setInput(PRESETS.clean)} style={presetBtnStyle}>
              Чистый → ALLOW
            </button>
          </div>
        </div>
      </header>

      <section style={metricsRowStyle}>
        <div style={metricCardStyle}>
          <div style={labelStyle}>Действие</div>
          {result && badge ? (
            <>
              <span
                style={{
                  ...actionBadgeStyle,
                  backgroundColor: badge.bg,
                  color: badge.fg,
                  borderColor: badge.border,
                }}
              >
                {result.action}
              </span>
              <div style={metricHintStyle}>
                HTTP {result.status} · {ACTION_HINT[result.action]}
              </div>
            </>
          ) : (
            <div style={emptyMetricStyle}>ожидает проверки</div>
          )}
        </div>

        <div style={metricCardStyle}>
          <div style={labelStyle}>Время обработки</div>
          {result ? (
            <div style={metricValueStyle}>{result.latency_ms.toFixed(1)} ms</div>
          ) : (
            <div style={emptyMetricStyle}>ожидает проверки</div>
          )}
        </div>

        <div style={metricCardStyle}>
          <div style={labelStyle}>Найдено сущностей</div>
          {result ? (
            <>
              <div style={metricValueStyle}>{result.entities.length}</div>
              <div style={entityRowStyle}>
                {result.entities.length > 0 ? (
                  result.entities.map((entity) => (
                    <span key={entity} style={entityChipStyle(entity)}>
                      {entity}
                    </span>
                  ))
                ) : (
                  <span style={metricHintStyle}>совпадений нет</span>
                )}
              </div>
            </>
          ) : (
            <div style={emptyMetricStyle}>ожидает проверки</div>
          )}
        </div>
      </section>

      <section style={workspaceStyle}>
        <div style={panelStyle}>
          <div style={labelStyle}>Входной JSON</div>
          <textarea
            value={input}
            onChange={(e) => setInput(e.target.value)}
            rows={16}
            spellCheck={false}
            aria-label="Входной JSON"
            style={textareaStyle}
          />
          {error && <p style={errorStyle}>{error}</p>}
          <button
            type="button"
            onClick={handleInspect}
            disabled={loading}
            style={{
              ...primaryBtnStyle,
              opacity: loading ? 0.7 : 1,
              cursor: loading ? 'wait' : 'pointer',
            }}
          >
            {loading ? 'Проверка…' : 'Проверить'}
          </button>
        </div>

        <div style={resultColumnStyle}>
          <div style={panelStyle}>
            <div style={labelStyle}>Подсветка PII во входном тексте</div>
            <pre style={preStyle}>{highlightPII(input)}</pre>
          </div>
          <div style={panelStyle}>
            <div style={labelStyle}>Результат после DLP</div>
            <pre
              style={{
                ...preStyle,
                borderColor: result && badge ? badge.border : T.border,
              }}
            >
              {result ? result.masked : 'Нажмите «Проверить», чтобы запустить инспекцию'}
            </pre>
          </div>
        </div>
      </section>

      <footer style={footerStyle}>
        Тестовые данные синтетические. Номер карты {TEST_CARD} — Luhn-валидный тестовый,
        а не реквизиты реальной карты.
      </footer>
    </main>
  );
}

const pageStyle: React.CSSProperties = {
  minHeight: '100vh',
  backgroundColor: T.pageBg,
  color: T.text,
  fontFamily: UI_FONT,
  padding: '24px clamp(16px, 4vw, 40px) 40px',
  boxSizing: 'border-box',
};

const headerStyle: React.CSSProperties = {
  display: 'flex',
  flexWrap: 'wrap',
  gap: 16,
  alignItems: 'flex-start',
  justifyContent: 'space-between',
  paddingBottom: 20,
  borderBottom: `1px solid ${T.border}`,
  marginBottom: 20,
};

const headerRightStyle: React.CSSProperties = {
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'flex-end',
  gap: 10,
  minWidth: 0,
};

const titleStyle: React.CSSProperties = {
  margin: 0,
  fontSize: 'clamp(18px, 2.4vw, 24px)',
  fontWeight: 600,
  letterSpacing: '-0.01em',
};

const subtitleStyle: React.CSSProperties = {
  margin: '6px 0 0',
  color: T.muted,
  fontSize: 13,
  fontFamily: MONO_FONT,
};

const presetRowStyle: React.CSSProperties = {
  display: 'flex',
  flexWrap: 'wrap',
  gap: 8,
  justifyContent: 'flex-end',
};

const presetBtnStyle: React.CSSProperties = {
  padding: '6px 12px',
  backgroundColor: '#1F2937',
  color: '#E5E7EB',
  border: '1px solid #374151',
  borderRadius: 6,
  fontSize: 12,
  fontFamily: UI_FONT,
  cursor: 'pointer',
  whiteSpace: 'nowrap',
};

const metricsRowStyle: React.CSSProperties = {
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 220px), 1fr))',
  gap: 16,
  marginBottom: 20,
};

const workspaceStyle: React.CSSProperties = {
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 380px), 1fr))',
  gap: 20,
  alignItems: 'start',
};

const resultColumnStyle: React.CSSProperties = {
  display: 'flex',
  flexDirection: 'column',
  gap: 16,
  minWidth: 0,
};

const panelStyle: React.CSSProperties = {
  backgroundColor: T.cardBg,
  border: `1px solid ${T.border}`,
  borderRadius: 8,
  padding: 16,
  minWidth: 0,
};

const metricCardStyle: React.CSSProperties = {
  backgroundColor: T.cardBg,
  border: `1px solid ${T.border}`,
  borderRadius: 8,
  padding: 16,
  minWidth: 0,
};

const labelStyle: React.CSSProperties = {
  fontSize: 11,
  textTransform: 'uppercase',
  letterSpacing: '0.06em',
  color: T.muted,
};

const metricValueStyle: React.CSSProperties = {
  marginTop: 8,
  fontSize: 24,
  fontWeight: 700,
  fontFamily: MONO_FONT,
  fontVariantNumeric: 'tabular-nums',
  lineHeight: 1.2,
};

const metricHintStyle: React.CSSProperties = {
  marginTop: 6,
  fontSize: 12,
  color: T.muted,
  fontFamily: MONO_FONT,
};

const emptyMetricStyle: React.CSSProperties = {
  marginTop: 8,
  fontSize: 14,
  color: '#6B7280',
  fontFamily: MONO_FONT,
};

const actionBadgeStyle: React.CSSProperties = {
  display: 'inline-block',
  marginTop: 8,
  padding: '4px 12px',
  borderRadius: 4,
  border: '1px solid',
  fontFamily: MONO_FONT,
  fontWeight: 700,
  fontSize: 14,
  letterSpacing: '0.04em',
};

const entityRowStyle: React.CSSProperties = {
  display: 'flex',
  flexWrap: 'wrap',
  gap: 6,
  marginTop: 8,
};

const entityChipStyle = (entity: string): React.CSSProperties => {
  const palette =
    entity === 'CREDIT_CARD'
      ? { bg: T.blockBg, fg: '#FCA5A5', border: T.block }
      : entity === 'EMAIL_ADDRESS'
        ? { bg: T.maskBg, fg: '#FDE68A', border: T.mask }
        : { bg: 'rgba(96, 165, 250, 0.16)', fg: '#93C5FD', border: '#3B82F6' };
  return {
    padding: '2px 8px',
    borderRadius: 4,
    backgroundColor: palette.bg,
    color: palette.fg,
    border: `1px solid ${palette.border}`,
    fontFamily: MONO_FONT,
    fontSize: 11,
    whiteSpace: 'nowrap',
  };
};

const textareaStyle: React.CSSProperties = {
  width: '100%',
  boxSizing: 'border-box',
  marginTop: 10,
  padding: 12,
  backgroundColor: T.pageBg,
  color: T.text,
  border: `1px solid ${T.border}`,
  borderRadius: 6,
  fontFamily: MONO_FONT,
  fontVariantNumeric: 'tabular-nums',
  fontSize: 13,
  lineHeight: 1.55,
  resize: 'vertical',
};

const preStyle: React.CSSProperties = {
  margin: '10px 0 0',
  padding: 12,
  backgroundColor: T.pageBg,
  border: `1px solid ${T.border}`,
  borderRadius: 6,
  fontFamily: MONO_FONT,
  fontVariantNumeric: 'tabular-nums',
  fontSize: 13,
  lineHeight: 1.55,
  whiteSpace: 'pre-wrap',
  wordBreak: 'break-word',
  overflowX: 'auto',
  minHeight: 96,
  color: '#D1D5DB',
};

const markCard: React.CSSProperties = {
  background: T.blockBg,
  color: '#FCA5A5',
  borderBottom: `1px solid ${T.block}`,
  padding: '0 2px',
  borderRadius: 2,
};

const markEmail: React.CSSProperties = {
  background: T.maskBg,
  color: '#FDE68A',
  borderBottom: `1px solid ${T.mask}`,
  padding: '0 2px',
  borderRadius: 2,
};

const errorStyle: React.CSSProperties = {
  color: '#F87171',
  fontSize: 13,
  margin: '10px 0 0',
  fontFamily: MONO_FONT,
  wordBreak: 'break-word',
};

const primaryBtnStyle: React.CSSProperties = {
  marginTop: 12,
  padding: '10px 22px',
  backgroundColor: T.allow,
  color: '#04120C',
  fontWeight: 600,
  fontSize: 14,
  fontFamily: UI_FONT,
  border: 'none',
  borderRadius: 6,
};

const dotStyle = (state: 'checking' | 'online' | 'offline'): React.CSSProperties => ({
  display: 'inline-block',
  width: 6,
  height: 6,
  borderRadius: '50%',
  marginRight: 6,
  backgroundColor:
    state === 'online' ? T.allow : state === 'offline' ? T.block : T.muted,
});

const proxyBadgeStyle = (state: 'checking' | 'online' | 'offline'): React.CSSProperties => ({
  display: 'inline-flex',
  alignItems: 'center',
  padding: '4px 10px',
  borderRadius: 999,
  border: `1px solid ${state === 'offline' ? T.block : T.border}`,
  backgroundColor: state === 'offline' ? T.blockBg : 'transparent',
  color: state === 'offline' ? '#FCA5A5' : T.muted,
  fontFamily: MONO_FONT,
  fontSize: 11,
  whiteSpace: 'nowrap',
});

const footerStyle: React.CSSProperties = {
  marginTop: 28,
  paddingTop: 16,
  borderTop: `1px solid ${T.border}`,
  color: '#6B7280',
  fontSize: 12,
  fontFamily: MONO_FONT,
};
