MINIKUBE_PROFILE ?= dlp-mvp
MINIKUBE_CPUS    ?= 4
MINIKUBE_MEMORY  ?= 8192
TEST_IMAGE       ?= golang:1.22

# Envoy Gateway v1.3.3: первая ветка с processingMode.allowModeOverride, без
# которого Envoy игнорирует mode_override адаптера (Response Handshake и
# проход не-JSON без буферизации).
# Ставится манифестами релиза, а не helm: helm на этой машине не может ходить в
# OCI-реестр (docker-credential-desktop.exe -> «pass store is uninitialized»).
ENVOY_GATEWAY_VERSION  ?= v1.3.3
ENVOY_GATEWAY_MANIFEST ?= https://github.com/envoyproxy/gateway/releases/download/$(ENVOY_GATEWAY_VERSION)/install.yaml

GATEWAY_NAMESPACE  ?= envoy-gateway-system
GATEWAY_NAME       ?= envoy-dlp-gateway
DEMO_HOST          ?= demo.local
LOCAL_GATEWAY_PORT ?= 10080
# По умолчанию localhost:3000; значение переопределяется,
# если порт уже занят другим процессом на хосте.
GRAFANA_LOCAL_PORT ?= 3000

REGISTRY ?= ghcr.io/paveldemyanenko
VERSION  ?= 0.1.0
IMAGES = dlp-presidio:mvp dlp-adapter:mvp dlp-demo-app:mvp

.PHONY: up build-images pull-images load-images envoy-gateway test demo bench web dashboard logs down

build-images:
	docker build -t dlp-presidio:mvp ./presidio
	docker build -t dlp-adapter:mvp ./adapter
	docker build -t dlp-demo-app:mvp ./demo-app

# Готовые образы из GHCR: не требуется локальная сборка (у Presidio она самая
# долгая — скачивание spaCy-моделей). Запуск: make up PREBUILT=1
pull-images:
	docker pull $(REGISTRY)/dlp-guardrail-presidio:$(VERSION) && docker tag $(REGISTRY)/dlp-guardrail-presidio:$(VERSION) dlp-presidio:mvp
	docker pull $(REGISTRY)/dlp-guardrail-adapter:$(VERSION) && docker tag $(REGISTRY)/dlp-guardrail-adapter:$(VERSION) dlp-adapter:mvp
	docker pull $(REGISTRY)/dlp-guardrail-demo-app:$(VERSION) && docker tag $(REGISTRY)/dlp-guardrail-demo-app:$(VERSION) dlp-demo-app:mvp

ifeq ($(PREBUILT),1)
load-images: pull-images
else
load-images: build-images
endif
# minikube с драйвером docker работает на containerd, поэтому `minikube docker-env`
# складывает образы в docker-демон, который kubelet не видит. Грузим в узел явно.
load-images:
	$(foreach img,$(IMAGES),minikube -p $(MINIKUBE_PROFILE) image load $(img) && ) true

envoy-gateway:
	kubectl apply --server-side --force-conflicts -f $(ENVOY_GATEWAY_MANIFEST)
	kubectl -n envoy-gateway-system rollout status deployment/envoy-gateway --timeout=300s

up:
	@bash deploy/minikube-start.sh
	@$(MAKE) envoy-gateway
	@$(MAKE) load-images
	kubectl apply -f deploy/envoy-gateway.yaml
	kubectl apply -f deploy/presidio.yaml
	kubectl apply -f deploy/adapter.yaml
	kubectl apply -f deploy/demo-app.yaml
	kubectl apply -f deploy/httproute.yaml
	kubectl apply -f deploy/envoy-extension-policy.yaml
	kubectl apply -f deploy/cilium-network-policy.yaml
	kubectl create namespace monitoring --dry-run=client -o yaml | kubectl apply -f -
	kubectl create configmap grafana-dlp-dashboard -n monitoring \
		--from-file=dlp-guardrail-mvp.json=deploy/grafana-dashboard.json \
		--dry-run=client -o yaml | kubectl apply -f -
	kubectl apply -f deploy/monitoring.yaml
	# minikube image load обновляет тег :mvp в узле, но kubelet не перезапускает
	# работающие поды при неизменном имени образа и IfNotPresent: без restart
	# под остался бы на старом образе даже после пересборки.
	kubectl rollout restart deployment/presidio deployment/guardrail-adapter deployment/demo-app
	kubectl -n monitoring rollout status deployment/prometheus --timeout=300s
	kubectl -n monitoring rollout status deployment/grafana --timeout=300s
	kubectl rollout status deployment/presidio --timeout=600s
	kubectl rollout status deployment/guardrail-adapter --timeout=300s
	kubectl rollout status deployment/demo-app --timeout=300s
	@echo ""
	@echo "Стек поднят. Проверка: make demo   Дашборд: make dashboard"

# Unit-тесты адаптера (gofmt + go vet + go test -race) в контейнере: локальный Go не требуется.
test:
	docker run --rm \
		-v $(CURDIR)/adapter:/src \
		-w /src \
		-v dlp-go-mod:/go/pkg/mod \
		-v dlp-go-build:/root/.cache/go-build \
		$(TEST_IMAGE) \
		sh -c 'set -e; go mod tidy; gofmt -l . > /tmp/fmt; if [ -s /tmp/fmt ]; then echo "gofmt required:"; cat /tmp/fmt; exit 1; fi; go vet ./...; go test -race -count=1 ./...'

demo:
	@bash deploy/demo-check.sh

# Нагрузочный тест: 100 RPS, 30s, целевой порог p99 < 100ms.
# Переопределяемо: make bench RATE=50 DURATION=10s
bench:
	@bash deploy/bench.sh

# Демо-страница: http://localhost:3210/demo
# MODE=dev запускает next dev вместо production-сборки.
web:
	@bash deploy/web-demo.sh

dashboard:
	@echo "Grafana: http://localhost:$(GRAFANA_LOCAL_PORT) (admin/admin, дашборд «DLP Guardrail»)"
	@echo "Если порт занят другим процессом: make dashboard GRAFANA_LOCAL_PORT=3300"
	kubectl -n monitoring port-forward svc/grafana $(GRAFANA_LOCAL_PORT):80

logs:
	kubectl logs -l app=guardrail-adapter --tail=100 -f

down:
	minikube delete --profile $(MINIKUBE_PROFILE)
