#!/usr/bin/env bash
# 端到端冒烟测试：临时 PostgreSQL + SNMP 模拟器 + hub 全链路。
# 前置：docker 可用、已执行 make backend（bin/go-mon-hub 存在）。
set -euo pipefail
cd "$(dirname "$0")/.."

HUB_PORT=8090
DB_PORT=5433
SIM_PORT=1161
COOKIE=/tmp/go-mon-smoke-cookies.txt
PASS=smoke123

cleanup() {
  [[ -n "${HUB_PID:-}" ]] && kill "$HUB_PID" 2>/dev/null || true
  [[ -n "${SIM_PID:-}" ]] && kill "$SIM_PID" 2>/dev/null || true
  docker rm -f go-mon-smoke-db >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "== 1. 启动临时 PostgreSQL (127.0.0.1:${DB_PORT}) =="
docker rm -f go-mon-smoke-db >/dev/null 2>&1 || true
docker run -d --name go-mon-smoke-db -p "${DB_PORT}":5432 \
  -e POSTGRES_USER=go-mon -e POSTGRES_PASSWORD=go-mon -e POSTGRES_DB=go-mon \
  postgres:18-alpine >/dev/null
for i in $(seq 1 30); do
  docker exec go-mon-smoke-db pg_isready -U go-mon >/dev/null 2>&1 && break
  sleep 1
done
echo "   PostgreSQL ready"

echo "== 2. 启动 SNMP 模拟器 (udp/${SIM_PORT}) =="
python3 scripts/snmp_sim.py "${SIM_PORT}" >/tmp/go-mon-sim.log 2>&1 &
SIM_PID=$!
sleep 1
echo "   simulator pid=${SIM_PID}"

echo "== 3. 启动 hub =="
# 冒烟用 agent 互联端口隔离到 18091，避免与生产 hub 的 :8091 冲突
GOMON_ADMIN_PASSWORD="${PASS}" \
GOMON_DATABASE_URL="postgres://go-mon:go-mon@127.0.0.1:${DB_PORT}/go-mon?sslmode=disable" \
GOMON_AGENT_HTTP_ADDR="127.0.0.1:18091" \
  ./bin/go-mon-hub >/tmp/go-mon-hub.log 2>&1 &
HUB_PID=$!
for i in $(seq 1 30); do
  curl -sf "http://127.0.0.1:${HUB_PORT}/api/health" >/dev/null 2>&1 && break
  sleep 1
done
grep -o '"password":"[^"]*"' /tmp/go-mon-hub.log >/dev/null 2>&1 || true
echo "   hub pid=${HUB_PID}"

echo "== 4. 登录 =="
curl -sf -c "${COOKIE}" -H 'Content-Type: application/json' \
  -d "{\"username\":\"admin\",\"password\":\"${PASS}\"}" \
  "http://127.0.0.1:${HUB_PORT}/api/auth/login"
echo ""

echo "== 5. 创建设备（挂载两个内置模板，指向模拟器） =="
TIDS=$(curl -sf -b "${COOKIE}" "http://127.0.0.1:${HUB_PORT}/api/templates" \
  | python3 -c "import json,sys; print(json.dumps([t['id'] for t in json.load(sys.stdin)]))")
echo "   template ids: ${TIDS}"
curl -sf -b "${COOKIE}" -H 'Content-Type: application/json' \
  -d "{\"name\":\"sim-sw-01\",\"host\":\"127.0.0.1\",\"port\":${SIM_PORT},\"template_ids\":${TIDS},\"auth\":{\"version\":\"2c\",\"community\":\"public\"}}" \
  "http://127.0.0.1:${HUB_PORT}/api/devices"
echo ""

echo "== 6. 等待两轮采集（接口组 60s 间隔，第二轮才有速率） =="
sleep 75

echo "== 7. 校验 =="
STATUS=$(curl -sf -b "${COOKIE}" "http://127.0.0.1:${HUB_PORT}/api/devices" | python3 -c "import json,sys; d=json.load(sys.stdin)[0]; print(d['status'], d['last_error'])")
echo "   device status: ${STATUS}"
SERIES_COUNT=$(curl -sf -b "${COOKIE}" "http://127.0.0.1:${HUB_PORT}/api/devices/1/series" | python3 -c "import json,sys; print(len(json.load(sys.stdin)))")
echo "   series count: ${SERIES_COUNT}"
NOW=$(date +%s)
SAMPLE=$(curl -sf -b "${COOKIE}" "http://127.0.0.1:${HUB_PORT}/api/devices/1/metrics?from=$((NOW-120))&to=${NOW}&keys=d1/interfaces/ifHCInOctets/3,d1/interfaces/ifOperStatus/3,d1/system/sysName" )
echo "   sample query: ${SAMPLE:0:400}"

if [[ "${STATUS}" == available* ]] && [[ "${SERIES_COUNT}" -gt 10 ]]; then
  echo ""
  echo "SMOKE PASS ✓"
else
  echo ""
  echo "SMOKE FAIL ✗ （hub 日志：/tmp/go-mon-hub.log，模拟器日志：/tmp/go-mon-sim.log）"
  exit 1
fi
