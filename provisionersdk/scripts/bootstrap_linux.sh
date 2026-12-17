#!/usr/bin/env sh
set -eux

BOOTSTRAP_LOG_ENTRIES=""

json_escape() {
	printf "%s" "$1" | LC_ALL=C tr "\000-\037" " " | LC_ALL=C sed "s/\\\\/\\\\\\\\/g; s/\"/\\\\\"/g"
}

record_bootstrap_log() {
	escaped_msg=$(json_escape "$2")
	entry="{\"level\":\"$1\",\"output\":\"${escaped_msg}\"}"
	if [ -z "${BOOTSTRAP_LOG_ENTRIES}" ]; then
		BOOTSTRAP_LOG_ENTRIES="${entry}"
	else
		BOOTSTRAP_LOG_ENTRIES="${BOOTSTRAP_LOG_ENTRIES},${entry}"
	fi
}

log_error() {
	echo >&2 "$1"
	record_bootstrap_log "error" "$1"
}

report_bootstrap_logs() {
	if [ "${AUTH_TYPE}" != "token" ] || [ -z "${CODER_AGENT_TOKEN:-}" ] || [ -z "${BOOTSTRAP_LOG_ENTRIES}" ]; then
		return 0
	fi

	base_url="${ACCESS_URL}"
	logs_url="${base_url%/}/api/v2/workspaceagents/me/logs"
	payload="{\"log_source_id\":\"${BOOTSTRAP_LOG_SOURCE_ID}\",\"logs\":[${BOOTSTRAP_LOG_ENTRIES}]}"
	max_attempts=12
	attempt=1

	# The bootstrap script can fail before terraform finishes committing the
	# agent token to coderd, so retry on 401 and transient errors.
	while [ "$attempt" -le "$max_attempts" ]; do
		if command -v curl >/dev/null 2>&1; then
			http_code=$(curl -sS --connect-timeout 5 --max-time 10 -o /dev/null -w "%{http_code}" -X PATCH \
				-H "Coder-Session-Token: ${CODER_AGENT_TOKEN}" \
				-H "Content-Type: application/json" \
				--data "${payload}" \
				"${logs_url}" 2>/dev/null || true)
			case "$http_code" in
			200 | 204)
				BOOTSTRAP_LOG_ENTRIES=""
				return 0
				;;
			400 | 403 | 404 | 413)
				return 0
				;;
			esac
		elif command -v wget >/dev/null 2>&1; then
			if wget -T 10 -qO /dev/null \
				--header="Coder-Session-Token: ${CODER_AGENT_TOKEN}" \
				--header="Content-Type: application/json" \
				--post-data="${payload}" \
				"${logs_url}" >/dev/null 2>&1; then
				BOOTSTRAP_LOG_ENTRIES=""
				return 0
			fi
		elif command -v busybox >/dev/null 2>&1; then
			if busybox wget -T 10 -qO /dev/null \
				--header="Coder-Session-Token: ${CODER_AGENT_TOKEN}" \
				--header="Content-Type: application/json" \
				--post-data="${payload}" \
				"${logs_url}" >/dev/null 2>&1; then
				BOOTSTRAP_LOG_ENTRIES=""
				return 0
			fi
		else
			return 0
		fi

		if [ "$attempt" -lt "$max_attempts" ]; then
			if [ "$attempt" -eq 1 ]; then
				sleep 1
			elif [ "$attempt" -eq 2 ]; then
				sleep 2
			else
				sleep 5
			fi
		fi
		attempt=$((attempt + 1))
	done
}

# Sleep for a good long while before exiting.
# This is to allow folks to exec into a failed workspace and poke around to
# troubleshoot.
waitonexit() {
	exit_code=$?
	set +e
	if [ "$exit_code" -eq 0 ]; then
		return 0
	fi
	if [ -z "${BOOTSTRAP_LOG_ENTRIES}" ]; then
		record_bootstrap_log "error" "Agent bootstrap script exited with non-zero code (${exit_code})."
	fi
	echo "=== Agent script exited with non-zero code (${exit_code}). Sleeping 24h to preserve logs..."
	report_bootstrap_logs
	sleep 86400
}
trap waitonexit EXIT

print_download_hint() {
	dl_tool="$1"
	dl_status="$2"
	case "${dl_tool}:${dl_status}" in
	curl:6)
		echo >&2 "Hint: DNS resolution failed for ${BINARY_URL}. Verify DNS settings inside the workspace and ensure the Coder access URL hostname resolves from this network."
		;;
	curl:7 | curl:28)
		echo >&2 "Hint: Could not connect to ${BINARY_URL}. Verify firewall rules, routing, and CODER_ACCESS_URL (localhost or 127.0.0.1 inside a container or VM refers to the workspace itself, not the Coder host)."
		;;
	curl:22 | wget:8)
		echo >&2 "Hint: Server returned an HTTP error for ${BINARY_URL}. Check reverse proxy configuration and verify that linux/${ARCH} is supported."
		;;
	curl:35 | curl:51 | curl:58 | curl:60 | wget:5)
		echo >&2 "Hint: TLS handshake or certificate verification failed for ${BINARY_URL}. Ensure ca-certificates is installed and any custom Coder server CA certificate is trusted inside the workspace."
		;;
	wget:4)
		echo >&2 "Hint: Network or DNS failure reaching ${BINARY_URL}. Verify DNS settings, firewall rules, and CODER_ACCESS_URL (localhost or 127.0.0.1 inside a container or VM refers to the workspace itself, not the Coder host)."
		;;
	esac
}

BINARY_DIR="${BINARY_DIR:-$(mktemp -d -t coder.XXXXXX)}"
BINARY_NAME=coder
BINARY_URL=${ACCESS_URL}bin/coder-linux-${ARCH}
cd "$BINARY_DIR"

# Attempt to download the coder agent.
# This could fail for a number of reasons, many of which are likely transient.
# So just keep trying!
reported_download_err=0
while :; do
	# Try a number of different download tools, as we don not know what we
	# will have available.
	status=""
	tool=""
	if command -v curl >/dev/null 2>&1; then
		tool="curl"
		curl -fsSL --compressed "${BINARY_URL}" -o "${BINARY_NAME}" && break
		status=$?
	elif command -v wget >/dev/null 2>&1; then
		tool="wget"
		wget -q "${BINARY_URL}" -O "${BINARY_NAME}" && break
		status=$?
	elif command -v busybox >/dev/null 2>&1; then
		tool="wget"
		busybox wget -q "${BINARY_URL}" -O "${BINARY_NAME}" && break
		status=$?
	else
		log_error "error: no download tool found, please install curl, wget or busybox wget (for example: apt-get install -y curl, apk add --no-cache curl, or dnf install -y curl)"
		exit 127
	fi
	echo "error: failed to download coder agent"
	echo "       command returned: ${status}"
	print_download_hint "${tool}" "${status}"
	if [ "$reported_download_err" -eq 0 ]; then
		case "${tool}:${status}" in
		curl:22 | wget:8)
			record_bootstrap_log "error" "ERROR [CODER_BOOTSTRAP_DOWNLOAD_HTTP_ERROR]: Server returned an HTTP error downloading ${BINARY_URL} (${tool} exit ${status}). Verify that linux/${ARCH} is supported (https://coder.com/docs/reference/api/initscript) and check reverse proxy configuration."
			report_bootstrap_logs
			reported_download_err=1
			;;
		esac
	fi
	echo "Trying again in 30 seconds..."
	sleep 30
done

if ! chmod +x "$BINARY_NAME"; then
	log_error "ERROR [CODER_BOOTSTRAP_EXEC_BLOCKED]: Failed to make ${BINARY_DIR}/${BINARY_NAME} executable. Check directory permissions or set BINARY_DIR to a writable directory."
	exit 1
fi

haslibcap2() {
	command -v setcap /dev/null 2>&1
	command -v capsh /dev/null 2>&1
}
printnetadminmissing() {
	echo "The root user does not have CAP_NET_ADMIN permission. " + \
		"If running in Docker, add the capability to the container for " + \
		"improved network performance."
	echo "This has security implications. See https://man7.org/linux/man-pages/man7/capabilities.7.html"
}

# Attempt to add CAP_NET_ADMIN to the agent binary. This allows us to increase
# network buffers which improves network transfer speeds.
if [ -n "${USE_CAP_NET_ADMIN:-}" ]; then
	# If running as root, we do not need to do anything.
	if [ "$(id -u)" -eq 0 ]; then
		echo "Running as root, skipping setcap"
		# Warn the user if root does not have CAP_NET_ADMIN.
		if ! capsh --has-p=CAP_NET_ADMIN; then
			printnetadminmissing
		fi

	# If not running as root, make sure we have sudo perms and the "setcap" +
	# "capsh" binaries exist.
	elif sudo -nl && haslibcap2; then
		# Make sure the root user has CAP_NET_ADMIN.
		if sudo -n capsh --has-p=CAP_NET_ADMIN; then
			sudo -n setcap CAP_NET_ADMIN=+ep ./$BINARY_NAME || true
		else
			printnetadminmissing
		fi

	# If we are not running as root, cant sudo, and "setcap" does not exist, we
	# cannot do anything.
	else
		echo "Unable to setcap agent binary. To enable improved network performance, " + \
			"give the agent passwordless sudo permissions and the \"setcap\" + \"capsh\" binaries."
		echo "This has security implications. See https://man7.org/linux/man-pages/man7/capabilities.7.html"
	fi
fi

export CODER_AGENT_AUTH="${AUTH_TYPE}"
export CODER_AGENT_URL="${ACCESS_URL}"

host_os=$(uname -s 2>/dev/null || echo "unknown")
host_arch=$(uname -m 2>/dev/null || echo "unknown")
arch_matched=1
case "${ARCH}:${host_arch}" in
amd64:x86_64 | amd64:amd64) ;;
arm64:aarch64 | arm64:arm64) ;;
armv7:armv7* | armv7:armv8l | armv7:armhf) ;;
*) arch_matched=0 ;;
esac

version_rc=0
raw_output=$(./"${BINARY_NAME}" --version 2>&1) || version_rc=$?
output=$(printf "%s\n" "${raw_output}" | head -n1)

if [ "$version_rc" -ne 0 ]; then
	if [ "$arch_matched" -eq 0 ] || printf "%s" "${raw_output}" | grep -qi "exec format error\|cannot execute binary file\|bad cpu type"; then
		log_error "ERROR [CODER_BOOTSTRAP_ARCH_MISMATCH]: Failed to execute downloaded agent binary (exit code ${version_rc}): OS or CPU architecture mismatch."
		log_error "Configured agent binary is linux/${ARCH}, but host reports ${host_os}/${host_arch}. Update os or arch on the coder_agent resource in your template (supported platforms: https://coder.com/docs/reference/api/initscript)."
		exit 2
	fi
	if printf "%s" "${raw_output}" | grep -qi "permission denied"; then
		log_error "ERROR [CODER_BOOTSTRAP_EXEC_BLOCKED]: Permission denied executing ${BINARY_DIR}/${BINARY_NAME} despite chmod +x (exit code ${version_rc})."
		log_error "The directory ${BINARY_DIR} may be mounted with noexec. Set BINARY_DIR to an executable directory in your template."
		exit 2
	fi
fi

if ! printf "%s\n" "${output}" | grep -q Coder; then
	log_error "ERROR: Downloaded agent binary returned unexpected version output [CODER_BOOTSTRAP_INVALID_BINARY]"
	log_error "${BINARY_NAME} --version output: \"${output}\""
	log_error "Hint: Verify that ${BINARY_URL} points directly to the Coder server and is not intercepted by a reverse proxy or authentication gateway."
	exit 2
fi

exec ./"${BINARY_NAME}" agent
