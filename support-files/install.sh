#!/usr/bin/env bash

set -euo pipefail

readonly REPOSITORY="OVINC-CN/PingProber"
readonly BINARY_NAME="pingprober"
readonly INSTALL_PATH="/usr/local/bin/${BINARY_NAME}"
readonly CONFIG_DIR="/etc/pingprober"
readonly CONFIG_PATH="${CONFIG_DIR}/config.yaml"
readonly SERVICE_NAME="pingprober.service"
readonly SERVICE_PATH="/etc/systemd/system/${SERVICE_NAME}"

TEMP_DIR=""

log() {
  printf '[pingprober] %s\n' "$*"
}

die() {
  printf '[pingprober] error: %s\n' "$*" >&2
  exit 1
}

cleanup() {
  if [[ -n "${TEMP_DIR}" && -d "${TEMP_DIR}" ]]; then
    rm -rf "${TEMP_DIR}"
  fi
}

require_command() {
  command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

validate_version() {
  local version="$1"
  [[ "${version}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] ||
    die "invalid version '${version}'; expected a semantic version such as v1.2.3 or v1.2.3-rc.1"
}

resolve_latest_version() {
  local effective_url
  effective_url="$(curl -fsSL -o /dev/null -w '%{url_effective}' \
    "https://github.com/${REPOSITORY}/releases/latest")" ||
    die "failed to resolve the latest stable release"

  local version="${effective_url%/}"
  version="${version##*/}"
  validate_version "${version}"
  printf '%s\n' "${version}"
}

detect_architecture() {
  case "$(uname -m)" in
    x86_64 | amd64)
      printf 'amd64\n'
      ;;
    aarch64 | arm64)
      printf 'arm64\n'
      ;;
    *)
      die "unsupported architecture: $(uname -m); supported architectures are amd64 and arm64"
      ;;
  esac
}

download() {
  local url="$1"
  local destination="$2"
  log "Downloading ${url}"
  curl -fL --retry 3 --retry-delay 1 -o "${destination}" "${url}" ||
    die "failed to download ${url}"
}

if [[ "${EUID}" -ne 0 ]]; then
  die "this installer must run as root; try: sudo $0${1:+ $1}"
fi

if [[ "$#" -gt 1 ]]; then
  die "usage: sudo $0 [version]"
fi

if [[ "$(uname -s)" != "Linux" ]]; then
  die "unsupported operating system: $(uname -s); this installer supports Linux only"
fi

for command_name in curl sha256sum systemctl install mktemp awk uname; do
  require_command "${command_name}"
done

ARCH="$(detect_architecture)"
if [[ "$#" -eq 1 ]]; then
  VERSION="$1"
  validate_version "${VERSION}"
else
  log "Resolving the latest stable release"
  VERSION="$(resolve_latest_version)"
fi

ASSET_NAME="pingprober_${VERSION}_linux_${ARCH}"
RELEASE_BASE_URL="https://github.com/${REPOSITORY}/releases/download/${VERSION}"
CONFIG_URL="https://raw.githubusercontent.com/${REPOSITORY}/${VERSION}/config.example.yaml"

TEMP_DIR="$(mktemp -d)"
trap cleanup EXIT

DOWNLOADED_BINARY="${TEMP_DIR}/${ASSET_NAME}"
CHECKSUMS_PATH="${TEMP_DIR}/SHA256SUMS"
DOWNLOADED_CONFIG="${TEMP_DIR}/config.example.yaml"

download "${RELEASE_BASE_URL}/${ASSET_NAME}" "${DOWNLOADED_BINARY}"
download "${RELEASE_BASE_URL}/SHA256SUMS" "${CHECKSUMS_PATH}"
download "${CONFIG_URL}" "${DOWNLOADED_CONFIG}"

EXPECTED_CHECKSUM="$(awk -v asset="${ASSET_NAME}" '$2 == asset { print $1 }' "${CHECKSUMS_PATH}")"
[[ "${EXPECTED_CHECKSUM}" =~ ^[0-9A-Fa-f]{64}$ ]] ||
  die "SHA256SUMS does not contain a valid checksum for ${ASSET_NAME}"
ACTUAL_CHECKSUM="$(sha256sum "${DOWNLOADED_BINARY}" | awk '{ print $1 }')"
[[ "${ACTUAL_CHECKSUM,,}" == "${EXPECTED_CHECKSUM,,}" ]] ||
  die "checksum verification failed for ${ASSET_NAME}"
log "Checksum verified for ${ASSET_NAME}"

chmod 0755 "${DOWNLOADED_BINARY}"
if [[ -f "${CONFIG_PATH}" ]]; then
  CONFIG_TO_VALIDATE="${CONFIG_PATH}"
  log "Preserving existing configuration at ${CONFIG_PATH}"
elif [[ -e "${CONFIG_PATH}" ]]; then
  die "configuration path exists but is not a regular file: ${CONFIG_PATH}"
else
  CONFIG_TO_VALIDATE="${DOWNLOADED_CONFIG}"
fi

log "Validating configuration ${CONFIG_TO_VALIDATE}"
"${DOWNLOADED_BINARY}" --config "${CONFIG_TO_VALIDATE}" --check-config ||
  die "configuration validation failed; no service changes were made"

install -d -m 0755 "$(dirname "${INSTALL_PATH}")" "${CONFIG_DIR}"
install -m 0755 "${DOWNLOADED_BINARY}" "${INSTALL_PATH}"
if [[ ! -e "${CONFIG_PATH}" ]]; then
  install -m 0644 "${DOWNLOADED_CONFIG}" "${CONFIG_PATH}"
  log "Created configuration at ${CONFIG_PATH}"
fi

cat >"${TEMP_DIR}/${SERVICE_NAME}" <<'EOF'
[Unit]
Description=PingProber ICMP latency exporter
After=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/pingprober --config /etc/pingprober/config.yaml
Restart=always
RestartSec=5
User=root
Group=root
StandardOutput=journal
StandardError=journal
SyslogIdentifier=node-exporter

[Install]
WantedBy=multi-user.target
EOF
install -m 0644 "${TEMP_DIR}/${SERVICE_NAME}" "${SERVICE_PATH}"

log "Reloading systemd and starting ${SERVICE_NAME}"
systemctl daemon-reload
systemctl enable "${SERVICE_NAME}"
if ! systemctl restart "${SERVICE_NAME}"; then
  systemctl status "${SERVICE_NAME}" --no-pager || true
  die "failed to start ${SERVICE_NAME}"
fi
if ! systemctl is-active --quiet "${SERVICE_NAME}"; then
  systemctl status "${SERVICE_NAME}" --no-pager || true
  die "${SERVICE_NAME} is not active"
fi

log "PingProber ${VERSION} is installed and running"
printf '  Binary:       %s\n' "${INSTALL_PATH}"
printf '  Configuration: %s\n' "${CONFIG_PATH}"
printf '  Service status: systemctl status %s\n' "${SERVICE_NAME}"
printf '  Service logs:   journalctl -u %s -f\n' "${SERVICE_NAME}"
