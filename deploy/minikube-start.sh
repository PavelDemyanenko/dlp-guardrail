#!/usr/bin/env bash
set -euo pipefail

PROFILE="${MINIKUBE_PROFILE:-dlp-mvp}"
CPUS="${MINIKUBE_CPUS:-4}"
MEMORY="${MINIKUBE_MEMORY:-8192}"
# v1.31.0: Envoy Gateway v1.3.3 собран на k8s.io/api v0.32 (client-go 1.32),
# поэтому сервер должен быть не старше одного минорного расстояния.
K8S_VERSION="${MINIKUBE_K8S_VERSION:-v1.31.0}"

if minikube status -p "${PROFILE}" >/dev/null 2>&1; then
  echo "[minikube] profile '${PROFILE}' already running"
else
  echo "[minikube] starting '${PROFILE}' (${CPUS} CPU, ${MEMORY} MiB, cni=cilium, runtime=containerd, k8s ${K8S_VERSION})"
  # --container-runtime=containerd обязателен: minikube v1.33 по умолчанию берёт
  # docker, а в kicbase-образе docker.service замаскирован, из-за чего старт
  # падает с "Failed to enable unit ... docker.service is masked" (minikube#7070).
  # Побочный эффект: `minikube docker-env` неприменим, образы грузятся через
  # `minikube image load` (см. цель load-images в Makefile).
  minikube start \
    --profile "${PROFILE}" \
    --cpus="${CPUS}" \
    --memory="${MEMORY}" \
    --cni=cilium \
    --container-runtime=containerd \
    --kubernetes-version="${K8S_VERSION}"
fi

kubectl config use-context "${PROFILE}"

# Для браузерного доступа к demo.local Service типа LoadBalancer, который
# создаёт Envoy Gateway, должен получить адрес. В minikube v1.33 addon service-lb
# отсутствует — есть только metallb либо `minikube tunnel` (требует root).
# На `make demo` это не влияет: deploy/demo-check.sh работает через port-forward.
if minikube addons enable --profile "${PROFILE}" service-lb >/dev/null 2>&1; then
  echo "[minikube] addon service-lb включён"
else
  echo "[minikube] addon service-lb недоступен в этой версии minikube:"
  echo "           Envoy Service типа LoadBalancer останется в состоянии <pending>."
  echo "           Для 'make demo' это не препятствие (используется port-forward),"
  echo "           для браузера нужен 'minikube tunnel -p ${PROFILE}' (требует root) или metallb."
fi

echo "[minikube] ожидаем готовности Cilium..."
kubectl -n kube-system rollout status daemonset/cilium --timeout=300s

echo "[minikube] версия Kubernetes:"
kubectl version -o json 2>/dev/null | python3 -c "import json,sys; d=json.load(sys.stdin); print('  server', d['serverVersion']['gitVersion'])" 2>/dev/null \
  || kubectl version --short 2>/dev/null || true
