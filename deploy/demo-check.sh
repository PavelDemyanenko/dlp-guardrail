#!/usr/bin/env bash
# Сквозной smoke-тест стека: BLOCK карты, MASK PII в ответе, точный
# Content-Length, проход не-JSON без буферизации, изоляция CiliumNetworkPolicy
# и Zero-PII в логах адаптера.
#
# Браузерный доступ к demo.local требует записи в /etc/hosts (нужен root), поэтому
# маршрутизация по Host проверяется через `kubectl port-forward` + `curl --resolve`:
# заголовок Host остаётся demo.local, а соединение идёт в локальный проброшенный
# порт Envoy Gateway.
#
# Все обращения через curlnp(): на этой машине в окружении задан
# http_proxy=http://192.168.1.1:8090, и без --noproxy '*' запрос к 127.0.0.1
# уходит в прокси и возвращает 502 вместо ответа кластера.
set -uo pipefail

PROFILE="${MINIKUBE_PROFILE:-dlp-mvp}"
NS="${APP_NAMESPACE:-default}"
# Envoy Gateway создаёт data-plane Service в своём namespace, а не в namespace Gateway.
ENVOY_NS="${GATEWAY_NAMESPACE:-envoy-gateway-system}"
HOST="${DEMO_HOST:-demo.local}"
PORT="${LOCAL_GATEWAY_PORT:-10080}"

# Тестовый номер обязан проходить проверку Луна — и Presidio, и
# re2 fallback отбрасывают невалидные.
CARD_OK="4276380012345679"
CARD_BAD="4276380012345678"
EMAIL="ivan.petrov@example.ru"

RESOLVE="${HOST}:${PORT}:127.0.0.1"
BASE="http://${HOST}:${PORT}"

passed=0
failed=0

ok()  { passed=$((passed+1)); printf '  PASS  %s\n' "$1"; }
bad() { failed=$((failed+1)); printf '  FAIL  %s\n        %s\n' "$1" "$2"; }
hdr() { printf '\n=== %s ===\n' "$1"; }

curlnp() { curl -s --noproxy '*' --max-time 20 "$@"; }

finish() {
  printf '\n=========================================\n'
  printf 'ИТОГ: %d пройдено, %d провалено\n' "${passed}" "${failed}"
  printf '=========================================\n'
  [ "${failed}" = "0" ] || exit 1
}

kubectl config use-context "${PROFILE}" >/dev/null 2>&1

# --- находим data-plane Service, созданный Envoy Gateway для нашего Gateway.
# Имя содержит хэш-суффикс (envoy-default-<gateway>-<hash>), поэтому ищем по метке.
GW="${GATEWAY_NAME:-envoy-dlp-gateway}"
SVC=$(kubectl -n "${ENVOY_NS}" get svc \
  -l "gateway.envoyproxy.io/owning-gateway-name=${GW}" \
  -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)
if [ -z "${SVC}" ]; then
  bad "не найден data-plane Service Envoy в ${ENVOY_NS} по метке owning-gateway-name=${GW}" \
      "проверьте: kubectl get gateway -A; kubectl get svc -n ${ENVOY_NS}"
  finish
fi

hdr "Проброс ${ENVOY_NS}/svc/${SVC} -> 127.0.0.1:${PORT}"
kubectl -n "${ENVOY_NS}" port-forward "svc/${SVC}" "${PORT}:80" >/tmp/dlp-portforward.log 2>&1 &
PF_PID=$!
trap 'kill ${PF_PID} 2>/dev/null || true' EXIT

ready=""
for _ in $(seq 1 40); do
  code=$(curlnp -o /dev/null -w '%{http_code}' --resolve "${RESOLVE}" "${BASE}/health" 2>/dev/null || true)
  if [ -n "${code}" ] && [ "${code}" != "000" ]; then ready="${code}"; break; fi
  sleep 1
done
if [ -z "${ready}" ]; then
  bad "Envoy Gateway не ответил через port-forward" "$(tail -5 /tmp/dlp-portforward.log)"
  finish
fi
ok "Envoy отвечает (HTTP ${ready} на /health)"

# --- BLOCK: блокировка карты в JSON-запросе
hdr "BLOCK: карта в JSON-запросе (ожидаем 422)"
code=$(curlnp --resolve "${RESOLVE}" -o /tmp/dlp-t1.json -w '%{http_code}' \
  -X POST "${BASE}/api/echo" -H 'Content-Type: application/json' \
  -d "{\"message\":\"pay with ${CARD_OK}\"}")
if [ "${code}" = "422" ]; then ok "POST /api/echo с картой -> HTTP 422"
else bad "POST /api/echo с картой" "HTTP ${code}, ожидалось 422; тело: $(cat /tmp/dlp-t1.json)"; fi
printf '        тело ответа: %s\n' "$(cat /tmp/dlp-t1.json)"

# --- MASK: маскирование в ответе + точный Content-Length
hdr "MASK: PII в JSON-ответе (ожидаем <EMAIL_ADDRESS> и <CREDIT_CARD>)"
# Тело пишем в файл, а не в $(...): command substitution отбрасывает завершающий
# перевод строки, который добавляет json.Encoder, и длина оказалась бы на байт меньше.
curlnp --resolve "${RESOLVE}" -o /tmp/dlp-t2.body -D /tmp/dlp-t2.h "${BASE}/api/user" >/dev/null
resp=$(cat /tmp/dlp-t2.body)
printf '        тело: %s\n' "${resp}"
case "${resp}" in
  *"<EMAIL_ADDRESS>"*) ok "email замаскирован в <EMAIL_ADDRESS>" ;;
  *) bad "email не замаскирован" "${resp}" ;;
esac
case "${resp}" in
  *"<CREDIT_CARD>"*) ok "карта замаскирована в <CREDIT_CARD>" ;;
  *) bad "карта не замаскирована" "${resp}" ;;
esac
case "${resp}" in
  *"${EMAIL}"*) bad "исходный email остался в ответе" "${resp}" ;;
  *) ok "исходный email отсутствует в ответе" ;;
esac
case "${resp}" in
  *"${CARD_OK}"*) bad "исходный номер карты остался в ответе" "${resp}" ;;
  *) ok "исходный номер карты отсутствует в ответе" ;;
esac

hdr "Content-Length точно равен длине тела"
cl=$(grep -i '^content-length:' /tmp/dlp-t2.h | tail -1 | tr -d '\r' | awk '{print $2}')
actual=$(wc -c < /tmp/dlp-t2.body | tr -d ' ')
if [ -n "${cl}" ] && [ "${cl}" = "${actual}" ]; then
  ok "Content-Length ${cl} == ${actual} байт тела"
else
  bad "Content-Length не совпадает" "заголовок='${cl:-отсутствует}', фактическая длина=${actual}"
fi

# --- не-JSON проходит насквозь
hdr "text/plain проходит без блокировки (ожидаем 200)"
code=$(curlnp --resolve "${RESOLVE}" -o /tmp/dlp-t4.txt -w '%{http_code}' \
  -X POST "${BASE}/api/echo" -H 'Content-Type: text/plain' \
  -d "plain text ${CARD_OK}")
if [ "${code}" = "200" ]; then ok "POST /api/echo text/plain -> HTTP 200"
else bad "POST /api/echo text/plain" "HTTP ${code}, ожидалось 200"; fi
printf '        тело: %s\n' "$(head -c 200 /tmp/dlp-t4.txt)"

# --- Контроль: Luhn-невалидный номер картой не считается
hdr "Контроль: Luhn-невалидный ${CARD_BAD} не блокируется"
code=$(curlnp --resolve "${RESOLVE}" -o /dev/null -w '%{http_code}' \
  -X POST "${BASE}/api/echo" -H 'Content-Type: application/json' \
  -d "{\"message\":\"pay with ${CARD_BAD}\"}")
if [ "${code}" = "200" ]; then ok "невалидный номер прошёл как 200 (Luhn-фильтр работает)"
else bad "невалидный номер" "HTTP ${code}, ожидалось 200"; fi

# --- Изоляция: реальный CiliumNetworkPolicy
hdr "Изоляция: прямой доступ к demo-app мимо Envoy заблокирован Cilium"
probe="dlp-probe-$$"
kubectl run "${probe}" --restart=Never --image=curlimages/curl:8.10.1 \
  --command -- sh -c "curl -s -o /dev/null -w '%{http_code}' --max-time 6 http://demo-app.${NS}.svc.cluster.local/api/user" \
  >/dev/null 2>&1
for _ in $(seq 1 45); do
  phase=$(kubectl get pod "${probe}" -o jsonpath='{.status.phase}' 2>/dev/null)
  { [ "${phase}" = "Succeeded" ] || [ "${phase}" = "Failed" ]; } && break
  sleep 2
done
direct=$(kubectl logs "${probe}" 2>/dev/null | tail -1 | tr -d '[:space:]')
probe_phase=$(kubectl get pod "${probe}" -o jsonpath='{.status.phase}' 2>/dev/null)
kubectl delete pod "${probe}" --wait=false >/dev/null 2>&1

case "${direct}" in
  200) bad "CiliumNetworkPolicy не работает" "прямой запрос к demo-app вернул 200" ;;
  000) ok "прямой запрос к demo-app заблокирован (curl вернул 000, соединение не установлено)" ;;
  "")  if [ "${probe_phase}" = "Failed" ]; then
         ok "прямой запрос к demo-app заблокирован (под завершился с Failed, ответа нет)"
       else
         bad "не удалось получить результат от проверочного пода" "phase='${probe_phase}'"
       fi ;;
  *)   bad "неожиданный ответ при прямом запросе к demo-app" "HTTP ${direct}" ;;
esac

# --- Zero-PII в логах адаптера
hdr "Zero-PII: в логах адаптера нет исходных значений"
logs=$(kubectl -n "${NS}" logs -l app=guardrail-adapter --tail=5000 2>/dev/null || true)
if [ -z "${logs}" ]; then
  bad "логи адаптера пусты" "kubectl -n ${NS} logs -l app=guardrail-adapter"
else
  leaks=$(printf '%s' "${logs}" | grep -cE "${CARD_OK}|${CARD_BAD}|${EMAIL}|Иван Петров" || true)
  if [ "${leaks}" = "0" ]; then
    ok "сырые PII в логах не найдены ($(printf '%s' "${logs}" | wc -l) строк просмотрено)"
  else
    bad "в логах адаптера найдены сырые PII" "${leaks} совпадений"
  fi
fi

finish
