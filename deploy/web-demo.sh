#!/usr/bin/env bash
# Поднимает демо-страницу против живого кластера.
#
# Браузер обращается только к /api/demo-proxy; серверный прокси
# ходит в Envoy Gateway через port-forward, подставляя заголовок Host: demo.local.
# Запись в /etc/hosts и root для этого не нужны.
set -uo pipefail

PROFILE="${MINIKUBE_PROFILE:-dlp-mvp}"
ENVOY_NS="${GATEWAY_NAMESPACE:-envoy-gateway-system}"
GW="${GATEWAY_NAME:-envoy-dlp-gateway}"
GW_PORT="${LOCAL_GATEWAY_PORT:-10080}"
WEB_PORT="${WEB_PORT:-3210}"
MODE="${MODE:-production}"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

kubectl config use-context "${PROFILE}" >/dev/null 2>&1
SVC=$(kubectl -n "${ENVOY_NS}" get svc \
  -l "gateway.envoyproxy.io/owning-gateway-name=${GW}" \
  -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)
if [ -z "${SVC}" ]; then
  echo "Не найден data-plane Service Envoy в ${ENVOY_NS} для Gateway ${GW}." >&2
  exit 1
fi

echo "[web] port-forward ${ENVOY_NS}/svc/${SVC} -> 127.0.0.1:${GW_PORT}"
kubectl -n "${ENVOY_NS}" port-forward "svc/${SVC}" "${GW_PORT}:80" >/tmp/dlp-web-pf.log 2>&1 &
PF_PID=$!

ready=""
for _ in $(seq 1 30); do
  code=$(curl -s --noproxy '*' -o /dev/null -w '%{http_code}' --max-time 3 \
    -H "Host: demo.local" "http://127.0.0.1:${GW_PORT}/health" 2>/dev/null || true)
  if [ -n "${code}" ] && [ "${code}" != "000" ]; then ready="${code}"; break; fi
  sleep 1
done
if [ -z "${ready}" ]; then
  echo "Шлюз не ответил через port-forward. Лог: /tmp/dlp-web-pf.log" >&2
  kill ${PF_PID} 2>/dev/null || true
  exit 1
fi

WEB_PID=""
cleanup() {
  [ -n "${WEB_PID}" ] && kill ${WEB_PID} 2>/dev/null || true
  kill ${PF_PID} 2>/dev/null || true
}
trap cleanup EXIT INT TERM

cd "${ROOT}/web"
export DEMO_APP_URL="http://127.0.0.1:${GW_PORT}"
export DEMO_HOST_HEADER="demo.local"

if [ "${MODE}" = "production" ]; then
  if [ ! -d .next ]; then
    echo "[web] собираю production-бандл (npm run build)..."
    npm run build || { echo "сборка не удалась" >&2; exit 1; }
  fi
  echo "[web] next start на порту ${WEB_PORT}"
  npx next start -p "${WEB_PORT}" &
else
  echo "[web] next dev на порту ${WEB_PORT}"
  npx next dev -p "${WEB_PORT}" &
fi
WEB_PID=$!

echo ""
echo "==========================================================="
echo " Демо-страница:  http://localhost:${WEB_PORT}/demo"
echo " Прокси:         http://localhost:${WEB_PORT}/api/demo-proxy"
echo " Остановка:      Ctrl+C"
echo "==========================================================="
echo ""

wait "${WEB_PID}"
