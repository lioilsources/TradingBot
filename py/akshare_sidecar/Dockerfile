# Build from py/: docker build -f akshare_sidecar/Dockerfile -t akshare-sidecar .
FROM python:3.12-slim
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 TZ=Asia/Shanghai
# tzdata: futu/ths format times in the process-local zone, which must be Asia/Shanghai.
RUN apt-get update && apt-get install -y --no-install-recommends tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --create-home --uid 10001 app
WORKDIR /app
RUN pip install --no-cache-dir "akshare==1.20.75" "pandas==2.3.3" "fastapi==0.165.2" "uvicorn==0.56.0"
COPY akshare_sidecar/ /app/akshare_sidecar/
USER app
EXPOSE 8111
HEALTHCHECK --interval=60s --timeout=10s CMD python -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8111/healthz', timeout=8)"
CMD ["uvicorn", "akshare_sidecar.app:app", "--host", "0.0.0.0", "--port", "8111"]
