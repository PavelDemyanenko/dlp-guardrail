// Copyright (c) 2026 Pavel Demyanenko. All rights reserved.
// SPDX-License-Identifier: MIT
//
// Серверный прокси демо-страницы. Браузер обращается ТОЛЬКО сюда:
// адрес Envoy Gateway и внутренние сервисы Kubernetes наружу не раскрываются.
import type { NextApiRequest, NextApiResponse } from 'next';
import http from 'node:http';
import https from 'node:https';

// Тестовый номер карты обязан проходить проверку Луна, иначе ни
// Presidio, ни re2 fallback не пометят его как CREDIT_CARD.
const TEST_CARD = '4276380012345679';

const DEMO_APP_URL = process.env.DEMO_APP_URL || 'http://demo.local';
// Envoy маршрутизирует по заголовку Host, поэтому при доступе через
// kubectl port-forward (DEMO_APP_URL=http://127.0.0.1:10080) заголовок
// всё равно обязан оставаться demo.local.
const DEMO_HOST_HEADER = process.env.DEMO_HOST_HEADER || 'demo.local';
const UPSTREAM_TIMEOUT_MS = Number(process.env.DEMO_PROXY_TIMEOUT_MS || 10000);

export type ActionType = 'BLOCK' | 'MASK' | 'ALLOW';

export interface ProxyResponse {
  action: ActionType;
  status: number;
  original: string;
  masked: string;
  entities: string[];
  latency_ms: number;
}

interface UpstreamResult {
  status: number;
  body: string;
}

// Заготовленный пример на случай, когда стенд недоступен: страница не должна
// встречать пользователя пустым редактором без объяснения.
const FALLBACK_SAMPLE = {
  customer: 'Иван Петров',
  email: 'ivan.petrov@example.ru',
  comment: `Оплата заказа картой ${TEST_CARD}`,
};

const ENTITY_TAGS = ['CREDIT_CARD', 'EMAIL_ADDRESS', 'PERSON'];

// Node-реализация fetch (undici) трактует заголовок Host как forbidden и не
// передаёт его, а для Envoy он маршрутизирующий. Поэтому запрос собирается
// на node:http, где Host задаётся явно.
function callUpstream(
  path: string,
  method: 'GET' | 'POST',
  body?: string,
): Promise<UpstreamResult> {
  return new Promise((resolve, reject) => {
    const target = new URL(DEMO_APP_URL);
    const isHttps = target.protocol === 'https:';
    const base = target.pathname.replace(/\/$/, '');

    const headers: Record<string, string | number> = {
      Host: DEMO_HOST_HEADER,
      Accept: 'application/json',
    };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      headers['Content-Length'] = Buffer.byteLength(body);
    }

    const request = (isHttps ? https : http).request(
      {
        hostname: target.hostname,
        port: target.port || (isHttps ? 443 : 80),
        path: `${base}${path}`,
        method,
        headers,
        timeout: UPSTREAM_TIMEOUT_MS,
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on('data', (chunk: Buffer) => chunks.push(chunk));
        res.on('error', reject);
        res.on('end', () =>
          resolve({
            status: res.statusCode ?? 502,
            body: Buffer.concat(chunks).toString('utf8'),
          }),
        );
      },
    );

    request.on('timeout', () =>
      request.destroy(new Error(`upstream timeout after ${UPSTREAM_TIMEOUT_MS}ms`)),
    );
    request.on('error', reject);
    if (body !== undefined) request.write(body);
    request.end();
  });
}

function roundMs(value: number): number {
  return Math.round(value * 10) / 10;
}

function prettyOrRaw(text: string): string {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

function detectEntityTags(text: string): string[] {
  return ENTITY_TAGS.filter((tag) => text.includes(`<${tag}>`));
}

export default async function handler(
  req: NextApiRequest,
  res: NextApiResponse<ProxyResponse | Record<string, unknown>>,
) {
  // GET — предзаполненный пример для редактора.
  if (req.method === 'GET') {
    try {
      const upstream = await callUpstream('/api/demo/sample', 'GET');
      if (upstream.status !== 200) {
        throw new Error(`sample endpoint returned HTTP ${upstream.status}`);
      }
      return res.status(200).json(JSON.parse(upstream.body));
    } catch (error) {
      return res.status(200).json({
        ...FALLBACK_SAMPLE,
        _notice: `стенд недоступен (${
          error instanceof Error ? error.message : 'unknown error'
        }), показан встроенный пример`,
      });
    }
  }

  if (req.method !== 'POST') {
    res.setHeader('Allow', 'GET, POST');
    return res.status(405).json({ error: 'Method Not Allowed' });
  }

  const rawPayload = typeof req.body === 'string' ? req.body : JSON.stringify(req.body);
  // performance.now() даёт доли миллисекунды: UI показывает формат «XX.X ms».
  const start = performance.now();

  try {
    const upstream = await callUpstream('/api/echo', 'POST', rawPayload);
    const latencyMs = roundMs(performance.now() - start);

    // HTTP 422 — адаптер отклонил запрос до.demo-app (BLOCK на карте).
    if (upstream.status === 422) {
      return res.status(200).json({
        action: 'BLOCK',
        status: 422,
        original: prettyOrRaw(rawPayload),
        masked: prettyOrRaw(upstream.body),
        entities: ['CREDIT_CARD'],
        latency_ms: latencyMs,
      });
    }

    // demo-app возвращает {"received": <тело запроса>, ...}. Адаптер маскирует
    // тело ещё на пути к приложению, поэтому received — это уже прошедший DLP
    // вариант исходного ввода; его и показываем как результат.
    let maskedDisplay = prettyOrRaw(upstream.body);
    try {
      const parsed = JSON.parse(upstream.body) as { received?: unknown };
      if (typeof parsed.received === 'string') {
        maskedDisplay = prettyOrRaw(parsed.received);
      }
    } catch {
      // тело не JSON — оставляем как есть
    }

    const entities = detectEntityTags(maskedDisplay);
    return res.status(200).json({
      action: entities.length > 0 ? 'MASK' : 'ALLOW',
      status: upstream.status,
      original: prettyOrRaw(rawPayload),
      masked: maskedDisplay,
      entities,
      latency_ms: latencyMs,
    });
  } catch (error) {
    return res.status(502).json({
      error: error instanceof Error ? error.message : 'Upstream proxy error',
      hint: `DEMO_APP_URL=${DEMO_APP_URL}, Host=${DEMO_HOST_HEADER}. Поднят ли стек (make up) и проброшен ли порт шлюза?`,
    });
  }
}
