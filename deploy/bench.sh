#!/usr/bin/env bash
# Запуск k6-бенчмарка через Envoy Gateway без записи в /etc/hosts:
# port-forward на локальный порт + подмена заголовка Host на demo.local.
set -uo pipefail

PROFILE="${MINIKUBE_PROFILE:-dlp-mvp}"
ENVOY_NS="${GATEWAY_NAMESPACE:-envoy-gateway-system}"
GW="${GATEWAY_NAME:-envoy-dlp-gateway}"
PORT="${LOCAL_GATEWAY_PORT:-10080}"
RATE="${RATE:-100}"
DURATION="${DURATION:-30s}"

K6="${K6_BIN:-k6}"
command -v "${K6}" >/dev/null 2>&1 || K6="${HOME}/.local/bin/k6"
if ! command -v "${K6}" >/dev/null 2>&1; then
  echo "k6 не найден ни в PATH, ни в ~/.local/bin." >&2
  echo "Установка: скачать бинарник с https://github.com/grafana/k6/releases" >&2
  exit 1
fi

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

kubectl config use-context "${PROFILE}" >/dev/null 2>&1
SVC=$(kubectl -n "${ENVOY_NS}" get svc \
  -l "gateway.envoyproxy.io/owning-gateway-name=${GW}" \
  -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)
if [ -z "${SVC}" ]; then
  echo "Не найден data-plane Service Envoy в ${ENVOY_NS} для Gateway ${GW}." >&2
  exit 1
fi

echo "[bench] port-forward ${ENVOY_NS}/svc/${SVC} -> 127.0.0.1:${PORT}"
kubectl -n "${ENVOY_NS}" port-forward "svc/${SVC}" "${PORT}:80" >/tmp/dlp-bench-pf.log 2>&1 &
PF_PID=$!
trap 'kill ${PF_PID} 2>/dev/null || true' EXIT

ready=""
for _ in $(seq 1 30); do
  code=$(curl -s --noproxy '*' -o /dev/null -w '%{http_code}' --max-time 3 \
    -H "Host: demo.local" "http://127.0.0.1:${PORT}/health" 2>/dev/null || true)
  if [ -n "${code}" ] && [ "${code}" != "000" ]; then ready="${code}"; break; fi
  sleep 1
done
if [ -z "${ready}" ]; then
  echo "Шлюз не ответил через port-forward. Лог: /tmp/dlp-bench-pf.log" >&2
  exit 1
fi
echo "[bench] шлюз отвечает (HTTP ${ready}); ${RATE} RPS на ${DURATION}"
echo ""

"${K6}" run \
  -e BASE_URL="http://127.0.0.1:${PORT}" \
  -e HOST_HEADER=demo.local \
  -e RATE="${RATE}" \
  -e DURATION="${DURATION}" \
  "${ROOT}/test/k6-mvp.js"
