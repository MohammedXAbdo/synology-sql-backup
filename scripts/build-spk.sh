#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="${VERSION:-1.5.0-0001}"
BUILD="${ROOT}/build"
DIST="${ROOT}/dist"
SPK_SRC="${ROOT}/spk"

echo "==> Generating PNG package icons..."
python3 "${ROOT}/scripts/generate-icons.py"

rm -rf "${BUILD}"
mkdir -p "${BUILD}" "${DIST}"

build_arch() {
    local arch_key="$1"
    local goarch="$2"
    local dsm_archs="$3"

    echo "==> Compiling static Go binary (${goarch}, CGO_ENABLED=0)..."
    local stage="${BUILD}/stage-${arch_key}"
    local payload="${stage}/payload"
    mkdir -p "${payload}/bin" "${payload}/etc" "${payload}/ui"

    CGO_ENABLED=0 GOOS=linux GOARCH="${goarch}" \
        go build -trimpath -ldflags="-s -w -X synosqlbackup/internal/config.DefaultVersion=${VERSION}" \
        -o "${payload}/bin/synosqlbackup" "${ROOT}/cmd/synosqlbackup"
    chmod 0755 "${payload}/bin/synosqlbackup"

    cp "${SPK_SRC}/package/etc/defaults.conf" "${payload}/etc/defaults.conf"
    cp -r "${SPK_SRC}/package/ui/"* "${payload}/ui/"

    # Build inner package.tgz (extracts to /var/packages/synosqlbackup/target/)
    tar -C "${payload}" --owner=0 --group=0 -czf "${stage}/package.tgz" .

    # Compute extractsize in KiB for INFO
    local extractsize
    extractsize=$(du -sk "${payload}" | awk '{print $1}')

    sed -e "s|@VERSION@|${VERSION}|g" \
        -e "s|@ARCH@|${dsm_archs}|g" \
        "${SPK_SRC}/INFO.template" > "${stage}/INFO"
    echo "extractsize=\"${extractsize}\"" >> "${stage}/INFO"

    cp -r "${SPK_SRC}/scripts" "${stage}/scripts"
    chmod 0755 "${stage}/scripts/"*
    cp -r "${SPK_SRC}/conf" "${stage}/conf"
    cp -r "${SPK_SRC}/WIZARD_UIFILES" "${stage}/WIZARD_UIFILES"
    cp "${SPK_SRC}/PACKAGE_ICON.PNG" "${stage}/PACKAGE_ICON.PNG"
    cp "${SPK_SRC}/PACKAGE_ICON_256.PNG" "${stage}/PACKAGE_ICON_256.PNG"

    local out="${DIST}/SynoSQLBackup_${arch_key}_${VERSION}.spk"
    tar -C "${stage}" --owner=0 --group=0 -cf "${out}" \
        INFO package.tgz scripts conf WIZARD_UIFILES PACKAGE_ICON.PNG PACKAGE_ICON_256.PNG

    echo "    -> Built ${out} ($(du -h "${out}" | awk '{print $1}'))"
}

build_arch "x86_64" "amd64" \
    "x86_64 apollolake avoton braswell broadwell broadwellnk broadwellnkv2 broadwellntbap bromolow cedarview coffeelake denverton epyc7002 geminilake geminilakenk grantley icelaked kvmx64 purley r1000 r1000nk skylaked v1000 v1000nk"

build_arch "aarch64" "arm64" \
    "aarch64 armv8 armada37xx rtd1296 rtd1619 rtd1619b"

echo
echo "==> Build complete:"
ls -lh "${DIST}"/*.spk
