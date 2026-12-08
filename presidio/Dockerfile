FROM mcr.microsoft.com/presidio-analyzer:2.2.355

# Реальное устройство базового образа (проверено на 2.2.355):
#   WORKDIR=/usr/bin/presidio-analyzer, зависимости стоят в poetry venv
#   (/root/.cache/pypoetry/virtualenvs/presidio-analyzer-*-py3.9), системный python
#   spaCy НЕ содержит; пути конфигов заданы ENV относительно WORKDIR; каталога
#   /usr/bin/conf в образе нет.
WORKDIR /usr/bin/presidio-analyzer

COPY nlp-config.yaml presidio_analyzer/conf/default.yaml

# Модели качаются на этапе сборки, в runtime загрузка из интернета запрещена.
# spaCy 3.7.5 -> spacy download сам берёт серию 3.7.x из таблицы совместимости.
# Слой намеренно до COPY остальных конфигов: правка recognizers.yaml не должна
# инвалидировать пятиминутную загрузку моделей.
RUN poetry run python install_nlp_models.py --conf_file presidio_analyzer/conf/default.yaml

# Штатный реестр не регистрирует паттернные recognizers для ru.
COPY recognizers.yaml presidio_analyzer/conf/default_recognizers.yaml
COPY analyzer.yaml presidio_analyzer/conf/default_analyzer.yaml

ENV NLP_CONF_FILE=presidio_analyzer/conf/default.yaml \
    RECOGNIZER_REGISTRY_CONF_FILE=presidio_analyzer/conf/default_recognizers.yaml \
    ANALYZER_CONF_FILE=presidio_analyzer/conf/default_analyzer.yaml \
    PORT=3000

EXPOSE 3000

# curl в python:3.9-slim отсутствует — проверка через stdlib.
HEALTHCHECK --interval=10s --timeout=3s --start-period=120s --retries=3 \
  CMD python -c "import sys,urllib.request; sys.exit(0 if urllib.request.urlopen('http://localhost:3000/health', timeout=2).status == 200 else 1)"
