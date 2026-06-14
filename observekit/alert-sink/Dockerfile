FROM python:3.12-slim

WORKDIR /app
COPY sink.py .

ENV PYTHONUNBUFFERED=1
EXPOSE 9094

RUN useradd --uid 10002 --no-create-home --shell /usr/sbin/nologin sink
USER 10002

HEALTHCHECK --interval=10s --timeout=3s --retries=5 \
    CMD python -c "import urllib.request; urllib.request.urlopen('http://localhost:9094/healthz')" || exit 1

CMD ["python", "sink.py"]
