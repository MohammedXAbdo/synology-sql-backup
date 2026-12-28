#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="${VERSION:-1.5.0-0001}"
SPK_X86="${ROOT}/dist/SynoSQLBackup_x86_64_${VERSION}.spk"
SPK_ARM="${ROOT}/dist/SynoSQLBackup_aarch64_${VERSION}.spk"

echo "==> Verifying SPK archives..."
for spk in "${SPK_X86}" "${SPK_ARM}"; do
    test -f "${spk}" || { echo "MISSING: ${spk}" >&2; exit 1; }
    entries="$(tar -tf "${spk}")"
    for req in INFO package.tgz scripts/start-stop-status scripts/postinst conf/privilege conf/resource WIZARD_UIFILES/install_uifile PACKAGE_ICON.PNG PACKAGE_ICON_256.PNG; do
        echo "${entries}" | grep -qx "${req}" || { echo "MISSING ${req} in ${spk}" >&2; exit 1; }
    done
    echo "    OK tar layout: $(basename "${spk}")"
done

TMP="$(mktemp -d /tmp/synosql-verify.XXXXXX)"
trap 'rm -rf "${TMP}"' EXIT

mkdir -p "${TMP}/x86" "${TMP}/arm"
tar -xf "${SPK_X86}" -C "${TMP}/x86"
tar -xf "${SPK_ARM}" -C "${TMP}/arm"

echo "==> Validating JSON manifests & DSM 7 least-privilege rule..."
python3 - "${TMP}/x86" <<'PY'
import json, os, sys
base = sys.argv[1]
json_files = [
    "conf/privilege",
    "conf/resource",
    "WIZARD_UIFILES/install_uifile",
    "WIZARD_UIFILES/install_uifile_ara",
    "WIZARD_UIFILES/uninstall_uifile",
]
for rel in json_files:
    p = os.path.join(base, rel)
    with open(p, "r", encoding="utf-8") as f:
        data = json.load(f)
    print(f"    OK JSON: {rel}")

with open(os.path.join(base, "conf/privilege"), "r", encoding="utf-8") as f:
    priv = json.load(f)
assert priv.get("defaults", {}).get("run-as") == "package", f"Invalid run-as: {priv}"
assert "root" not in json.dumps(priv), f"Forbidden root privilege in conf/privilege: {priv}"
print("    OK DSM 7 privilege sandbox verified (no root)")
PY

echo "==> Verifying INFO manifest and binary ELF architectures..."
grep -q 'os_min_ver="7.0-40000"' "${TMP}/x86/INFO"
mkdir -p "${TMP}/x86/target" "${TMP}/arm/target"
tar -xzf "${TMP}/x86/package.tgz" -C "${TMP}/x86/target"
tar -xzf "${TMP}/arm/package.tgz" -C "${TMP}/arm/target"

python3 - "${TMP}/x86/target/ui/config" <<'PY'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    cfg = json.load(f)
assert ".url" in cfg and "com.synosqlbackup.app" in cfg[".url"]
print("    OK JSON: ui/config")
PY

X86_INFO="$(file "${TMP}/x86/target/bin/synosqlbackup")"
ARM_INFO="$(file "${TMP}/arm/target/bin/synosqlbackup")"
echo "    x86_64: ${X86_INFO}"
echo "    aarch64: ${ARM_INFO}"
echo "${X86_INFO}" | grep -q "x86-64" && echo "${X86_INFO}" | grep -q "statically linked"
echo "${ARM_INFO}" | grep -q "aarch64" && echo "${ARM_INFO}" | grep -q "statically linked"

echo "==> Running simulated DSM 7 lifecycle & API roundtrip smoke test..."
SANDBOX="${TMP}/dsm7-sandbox"
export SYNOPKG_PKGDEST="${SANDBOX}/target"
export SYNOPKG_PKGVAR="${SANDBOX}/var"
export SYNOPKG_PKGETC="${SANDBOX}/etc"
export wizard_port="19850"
export wizard_backup_share="SQLBackups"

mkdir -p "${SANDBOX}"
cp -r "${TMP}/x86/target" "${SYNOPKG_PKGDEST}"
bash "${TMP}/x86/scripts/postinst"
grep -q '"port": "19850"' "${SYNOPKG_PKGDEST}/ui/config"

"${TMP}/x86/scripts/start-stop-status" start
"${TMP}/x86/scripts/start-stop-status" status

sleep 1
BIN_VER="$("${SYNOPKG_PKGDEST}/bin/synosqlbackup" --version)"
[ "${BIN_VER}" = "${VERSION}" ] || { echo "Expected --version=${VERSION}, got ${BIN_VER}" >&2; exit 1; }
echo "    OK --version (${BIN_VER})"

curl -fsS "http://127.0.0.1:19850/api/health" | grep -q '"status":"ok"'
echo "    OK /api/health"

FONT_BYTES="$(curl -fsS -o /dev/null -w '%{http_code}:%{size_download}' "http://127.0.0.1:19850/fonts/cairo-arabic-wght-normal.woff2")"
FONT_CODE="${FONT_BYTES%%:*}"
FONT_SIZE="${FONT_BYTES##*:}"
[ "${FONT_CODE}" = "200" ] && [ "${FONT_SIZE}" -gt 10000 ] || { echo "Offline font check failed: ${FONT_BYTES}" >&2; exit 1; }
echo "    OK /fonts/cairo-arabic-wght-normal.woff2 (${FONT_SIZE} bytes)"

UPD_JSON="$(curl -fsS "http://127.0.0.1:19850/api/system/update/status")"
echo "${UPD_JSON}" | grep -q "\"current_version\":\"${VERSION}\""
echo "${UPD_JSON}" | grep -q "\"package_source_url\":\"https://mohammedxabdo.github.io/synology-sql-backup/x86_64/index.json\""
echo "    OK /api/system/update/status (version + package_source_url)"

python3 "${ROOT}/scripts/build-catalog.py" \
    --version "${VERSION}" \
    --tag "v${VERSION%%-*}" \
    --repo "MohammedXAbdo/synology-sql-backup" \
    --base-url "https://mohammedxabdo.github.io/synology-sql-backup" \
    --dist "${ROOT}/dist" \
    --output "${TMP}/site"
for req_site in x86_64/index.json aarch64/index.json icon-72.png icon-256.png .nojekyll index.html; do
    test -f "${TMP}/site/${req_site}" || { echo "MISSING catalog file: ${req_site}" >&2; exit 1; }
done
echo "    OK scripts/build-catalog.py (x86_64/index.json, aarch64/index.json, icons, index.html)"

curl -fsS -X POST "http://127.0.0.1:19850/api/demo/seed" | grep -q "WIN-SQL2025-ERP"
echo "    OK /api/demo/seed"

SRV_ID="$(curl -fsS "http://127.0.0.1:19850/api/servers" | python3 -c 'import sys,json; print([s["id"] for s in json.load(sys.stdin)["servers"] if s["sql_major_version"]==17][0])')"
TASK_ID="$(curl -fsS -X POST "http://127.0.0.1:19850/api/tasks" \
    -H "Content-Type: application/json" \
    -d "{\"name\":\"SmokeTest\",\"server_id\":\"${SRV_ID}\",\"database_selection\":\"selected\",\"selected_databases\":[\"ERP_Production\"],\"enabled\":true,\"checksum\":true,\"verify_only\":true,\"compression_mode\":\"auto_smart\",\"encryption_enabled\":true,\"encryption_passphrase\":\"SmokeSecret#2025\",\"retention_mode\":\"chains\",\"retention_chains\":3}" \
    | python3 -c 'import sys,json; print(json.load(sys.stdin)["task"]["id"])')"

CLONE_CHECK="$(curl -fsS -X POST "http://127.0.0.1:19850/api/tasks/${TASK_ID}/clone" \
    | python3 -c 'import sys,json; t=json.load(sys.stdin)["task"]; print(t["id"]+"|"+t["name"]+"|"+str(t["has_encryption_key"]))')"
CLONE_ID="${CLONE_CHECK%%|*}"
CLONE_REST="${CLONE_CHECK#*|}"
CLONE_NAME="${CLONE_REST%%|*}"
CLONE_KEY="${CLONE_REST#*|}"
[ -n "${CLONE_ID}" ] && [ "${CLONE_ID}" != "${TASK_ID}" ] && [ "${CLONE_NAME}" = "SmokeTest (Copy)" ] && [ "${CLONE_KEY}" = "True" ] \
    || { echo "Task clone check failed: ${CLONE_CHECK} (src=${TASK_ID})" >&2; exit 1; }
echo "    OK POST /api/tasks/{id}/clone (${CLONE_NAME}, key preserved)"

JOB_ID="$(curl -fsS -X POST "http://127.0.0.1:19850/api/tasks/${TASK_ID}/run" \
    -H "Content-Type: application/json" -d '{"backup_type":"FULL"}' \
    | python3 -c 'import sys,json; print(json.load(sys.stdin)["job"]["id"])')"

for _ in $(seq 1 20); do
    ST="$(curl -fsS "http://127.0.0.1:19850/api/jobs/${JOB_ID}" | python3 -c 'import sys,json; print(json.load(sys.stdin)["job"]["status"])')"
    if [ "${ST}" = "completed" ]; then break; fi
    if [ "${ST}" = "failed" ]; then
        curl -fsS "http://127.0.0.1:19850/api/jobs/${JOB_ID}"
        "${TMP}/x86/scripts/start-stop-status" stop
        exit 1
    fi
    sleep 0.5
done
[ "${ST}" = "completed" ] || { echo "Backup job did not complete (status=${ST})" >&2; exit 1; }
echo "    OK FULL backup job completed (encrypted + checksum + verifyonly)"

# Test Restore dry-run plan + cross-version check (2025 -> 2016 must be rejected!)
SRV_2016="$(curl -fsS "http://127.0.0.1:19850/api/servers" | python3 -c 'import sys,json; print([s["id"] for s in json.load(sys.stdin)["servers"] if s["sql_major_version"]==13][0])')"
REC_ID="$(curl -fsS "http://127.0.0.1:19850/api/recovery/timeline?server_id=${SRV_ID}&database=ERP_Production" | python3 -c 'import sys,json; print(json.load(sys.stdin)["records"][0]["id"])')"
CV_OK="$(curl -fsS -X POST "http://127.0.0.1:19850/api/recovery/plan" \
    -H "Content-Type: application/json" \
    -d "{\"source_server_id\":\"${SRV_ID}\",\"source_database\":\"ERP_Production\",\"target_record_id\":\"${REC_ID}\",\"target_server_id\":\"${SRV_2016}\",\"target_database\":\"ERP_Down\"}" \
    | python3 -c 'import sys,json; print(json.load(sys.stdin)["cross_version_ok"])')"
[ "${CV_OK}" = "False" ] || { echo "Expected 2025->2016 cross-version restore to be blocked" >&2; exit 1; }
echo "    OK Cross-version downgrade guard (2025 -> 2016 blocked)"

# Test actual restore to new DB on same server
RST_JOB="$(curl -fsS -X POST "http://127.0.0.1:19850/api/recovery/restore" \
    -H "Content-Type: application/json" \
    -d "{\"source_server_id\":\"${SRV_ID}\",\"source_database\":\"ERP_Production\",\"target_record_id\":\"${REC_ID}\",\"target_server_id\":\"${SRV_ID}\",\"target_database\":\"ERP_SmokeRestored\",\"overwrite\":false}" \
    | python3 -c 'import sys,json; print(json.load(sys.stdin)["job"]["id"])')"

for _ in $(seq 1 20); do
    ST="$(curl -fsS "http://127.0.0.1:19850/api/jobs/${RST_JOB}" | python3 -c 'import sys,json; print(json.load(sys.stdin)["job"]["status"])')"
    if [ "${ST}" = "completed" ]; then break; fi
    if [ "${ST}" = "failed" ]; then
        curl -fsS "http://127.0.0.1:19850/api/jobs/${RST_JOB}"
        "${TMP}/x86/scripts/start-stop-status" stop
        exit 1
    fi
    sleep 0.5
done
[ "${ST}" = "completed" ] || { echo "Restore job failed (status=${ST})" >&2; exit 1; }
echo "    OK Decrypt + Restore job completed"

"${TMP}/x86/scripts/start-stop-status" stop
echo "==> ALL DSM 7 SPK VERIFICATION CHECKS PASSED!"
