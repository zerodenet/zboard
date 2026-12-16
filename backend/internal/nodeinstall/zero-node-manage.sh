#!/bin/sh
# Unified Zero node installer, frozen maintenance.notify.v1 handoff executor,
# rollback utility, and safe BBR manager.
# Managed by ZBoard. Designed to be readable, auditable, modifiable, and standalone-usable.
#
# Subcommands:
#   install         [--panel-url URL --node-id ID [--bootstrap-token TOKEN]]
#                   [--stage-dir DIR --operation-id ID --expected-sha SHA [--panel-url URL] [--source-id ID] [--enable-bbr]]
#   process-handoff Process /var/lib/zerodenet/maintenance/v1/request.json and flush pending HTTPS reports
#   maintain        <operation_id> [kind]
#   flush-reports   Retry delivering any persisted pending HTTPS maintenance report
#   rollback        <operation_id|latest>
#   repair-confirm  [operation_id]  Verify live Zero health and clear local rollback_failed handoff lock
#   start|stop|restart
#   uninstall       [--yes]
#   apply-bbr
#   status          [operation_id]
#   version
#
# Environment overrides (testing / explicit dev use):
#   ZBOARD_BOOTSTRAP_TOKEN     Preferred way to pass temporary bootstrap token (avoids ps CLI exposure)
#   ZERO_MANAGE_ROOT           Root filesystem prefix (default: empty / real root)
#   ZERO_SYSTEMCTL_BIN         systemctl executable (default: systemctl)
#   ZERO_SYSCTL_BIN            sysctl executable (default: sysctl)
#   ZERO_CONTROL_SOCKET        Zero control socket path (default: /run/zerodenet/control.sock)
#   ZERO_VERIFY_TIMEOUT        Seconds to wait for zero health check (default: 30)
#   ZERO_CURL_INSECURE         Set to 1 to pass -k to curl (explicit self-signed dev TLS only)
#   ZERO_ENABLE_MAINTENANCE_DIR Set to 1 to force --maintenance-dir in zero.service (test harness)
#   ZERO_SKIP_ROOT_CHECK       Set to 1 in unprivileged isolated test harness only
#   ZERO_SKIP_PLATFORM_CHECK   Set to 1 in non-Linux isolated test harness only
set -eu
umask 077

ZBOARD_MANAGE_SCRIPT_VERSION="1.2.0"

ROOT="${ZERO_MANAGE_ROOT:-}"
SYSTEMCTL="${ZERO_SYSTEMCTL_BIN:-systemctl}"
SYSCTL_BIN="${ZERO_SYSCTL_BIN:-sysctl}"
CONTROL_SOCKET="${ZERO_CONTROL_SOCKET:-$ROOT/run/zerodenet/control.sock}"
VERIFY_TIMEOUT="${ZERO_VERIFY_TIMEOUT:-30}"
CURL_INSECURE="${ZERO_CURL_INSECURE:-0}"

BIN_PATH="$ROOT/usr/local/bin/zero"
MANAGE_PATH="$ROOT/usr/local/sbin/zboard-zero-manage"
CLEANUP_PATH="$ROOT/usr/local/sbin/zboard-zero-cleanup"
ETC_DIR="$ROOT/etc/zerodenet"
GEN_DIR="$ETC_DIR/generations"
CURRENT_LINK="$ETC_DIR/current.json"
ZERO_ENV="$ETC_DIR/zero.env"
PANEL_ENV="$ETC_DIR/panel.env"
VAR_DIR="$ROOT/var/lib/zerodenet"
BACKUP_ROOT="$VAR_DIR/backups"
MAINT_ROOT="$VAR_DIR/maintenance"
MAINT_V1_DIR="$MAINT_ROOT/v1"
HANDOFF_LOCK="$MAINT_V1_DIR/handoff.lock"
REQUEST_FILE="$MAINT_V1_DIR/request.json"
RECEIPT_FILE="$MAINT_V1_DIR/receipt.json"
BINDING_FILE="$MAINT_V1_DIR/binding.json"
EXEC_DIR="$VAR_DIR/executor"
EXEC_LOCK="$EXEC_DIR/executor.lock"
PENDING_REPORT_FILE="$EXEC_DIR/pending-report.env"
BBR_BACKUP_FILE="$VAR_DIR/bbr-backup.env"
PUB_LOCK="$VAR_DIR/config-publication.lock"
EVENT_OUTBOX="$VAR_DIR/event-outbox.jsonl"
EVENT_OWNER_FILE="$VAR_DIR/zboard-event-state.owner"
UNIT_DIR="$ROOT/etc/systemd/system"
ZERO_UNIT="$UNIT_DIR/zero.service"
MAINT_PATH_UNIT="$UNIT_DIR/zboard-zero-maintenance.path"
MAINT_SVC_UNIT="$UNIT_DIR/zboard-zero-maintenance.service"
MAINT_TIMER_UNIT="$UNIT_DIR/zboard-zero-maintenance.timer"
LEGACY_MAINT_UNIT="$UNIT_DIR/zboard-zero-maintenance@.service"

log()  { printf '[zboard-zero] %s\n' "$*"; }
warn() { printf '[zboard-zero] WARN: %s\n' "$*" >&2; }
fail() { printf '[zboard-zero] ERROR: %s\n' "$*" >&2; exit 1; }

require_root() {
    if [ "${ZERO_SKIP_ROOT_CHECK:-0}" = "1" ]; then
        return 0
    fi
    [ "$(id -u)" = "0" ] || fail "must run as root (try: sudo sh ...)"
}

require_linux_x86_64() {
    if [ "${ZERO_SKIP_PLATFORM_CHECK:-0}" = "1" ]; then
        return 0
    fi
    [ "$(uname -s)" = "Linux" ] || fail "unsupported OS: $(uname -s) (Linux required)"
    arch="$(uname -m 2>/dev/null || printf unknown)"
    [ "$arch" = "x86_64" ] || fail "unsupported architecture: $arch (x86_64 required)"
}

reject_symlink_path() {
    rsp_path="$1"
    [ ! -L "$rsp_path" ] || fail "refusing symlink at security-sensitive path: $rsp_path"
}

ensure_handoff_v1_dir() {
    reject_symlink_path "$VAR_DIR"
    reject_symlink_path "$MAINT_ROOT"
    reject_symlink_path "$MAINT_V1_DIR"
    mkdir -p "$VAR_DIR" "$MAINT_ROOT" "$MAINT_V1_DIR" "$EXEC_DIR"
    chmod 0755 "$VAR_DIR" "$MAINT_ROOT" 2>/dev/null || true
    chmod 0700 "$MAINT_V1_DIR" "$EXEC_DIR"
    if [ "${ZERO_SKIP_ROOT_CHECK:-0}" != "1" ] && [ "$(id -u)" = "0" ]; then
        chown 0:0 "$MAINT_V1_DIR" "$EXEC_DIR" 2>/dev/null || true
    fi
}

acquire_lock_file() {
    alf_file="$1"
    alf_fd="$2"
    alf_wait="$3"
    alf_require_flock="${4:-0}"
    reject_symlink_path "$alf_file"
    if command -v flock >/dev/null 2>&1; then
        eval "exec $alf_fd>>\"\$alf_file\""
        chmod 0600 "$alf_file" 2>/dev/null || true
        if [ "${ZERO_SKIP_ROOT_CHECK:-0}" != "1" ] && [ "$(id -u)" = "0" ]; then
            chown 0:0 "$alf_file" 2>/dev/null || true
        fi
        if flock -w "$alf_wait" "$alf_fd"; then
            return 0
        fi
        eval "exec $alf_fd>&-" 2>/dev/null || true
        return 1
    fi
    if [ "$alf_require_flock" = "1" ] && [ "${ZERO_SKIP_PLATFORM_CHECK:-0}" != "1" ]; then
        warn "flock(1) is required to mutually exclude $alf_file with Zero kernel"
        return 1
    fi
    alf_dir="${alf_file}.d"
    alf_waited=0
    while ! mkdir "$alf_dir" 2>/dev/null; do
        if [ "$alf_waited" -ge "$alf_wait" ]; then
            return 1
        fi
        sleep 1
        alf_waited=$((alf_waited + 1))
    done
    return 0
}

release_lock_file() {
    rlf_file="$1"
    rlf_fd="${2:-}"
    if command -v flock >/dev/null 2>&1; then
        if [ -n "$rlf_fd" ]; then
            flock -u "$rlf_fd" 2>/dev/null || true
            eval "exec $rlf_fd>&-" 2>/dev/null || true
        fi
        return 0
    fi
    rmdir "${rlf_file}.d" 2>/dev/null || true
}

# Handoff lock MUST ONLY guard short local file transactions (never HTTP/network
# downloads or systemctl waits) and MUST always unlock+close FD 7 immediately.
acquire_handoff_lock() {
    acquire_lock_file "$HANDOFF_LOCK" 7 "${1:-10}" 1
}

release_handoff_lock() {
    release_lock_file "$HANDOFF_LOCK" 7
}

atomic_write_file() {
    awf_dest="$1"
    awf_mode="$2"
    awf_content="$3"
    awf_dir="${awf_dest%/*}"
    awf_name="${awf_dest##*/}"
    reject_symlink_path "$awf_dest"
    mkdir -p "$awf_dir" || return 1
    awf_tmp="$awf_dir/.${awf_name}.tmp.$$"
    rm -f "$awf_tmp"
    if ! printf '%s' "$awf_content" > "$awf_tmp"; then
        rm -f "$awf_tmp"
        return 1
    fi
    if ! chmod "$awf_mode" "$awf_tmp"; then
        rm -f "$awf_tmp"
        return 1
    fi
    if [ "${ZERO_SKIP_ROOT_CHECK:-0}" != "1" ] && [ "$(id -u)" = "0" ]; then
        case "$awf_dest" in
            "$MAINT_V1_DIR"/*) chown 0:0 "$awf_tmp" 2>/dev/null || true ;;
        esac
    fi
    if command -v sync >/dev/null 2>&1; then
        if [ "${ZERO_SKIP_PLATFORM_CHECK:-0}" = "1" ]; then
            sync "$awf_tmp" 2>/dev/null || true
        elif ! sync "$awf_tmp" 2>/dev/null; then
            # Fallback to global sync if filesystem/coreutils lacks single-file sync.
            sync || { rm -f "$awf_tmp"; return 1; }
        fi
    fi
    if ! mv -f "$awf_tmp" "$awf_dest"; then
        rm -f "$awf_tmp"
        return 1
    fi
    if command -v sync >/dev/null 2>&1; then
        if [ "${ZERO_SKIP_PLATFORM_CHECK:-0}" = "1" ]; then
            sync "$awf_dir" 2>/dev/null || true
        else
            sync "$awf_dir" 2>/dev/null || sync || return 1
        fi
    fi
    return 0
}

atomic_symlink_replace() {
    asr_target="$1"
    asr_link="$2"
    asr_tmp="${asr_link}.next.$$"
    rm -f "$asr_tmp"
    if ln -sfn "$asr_target" "$asr_tmp" 2>/dev/null && mv -Tf "$asr_tmp" "$asr_link" 2>/dev/null; then
        return 0
    fi
    rm -f "$asr_tmp"
    ln -sfn "$asr_target" "$asr_link"
}

detect_os() {
    if [ -r /etc/os-release ]; then
        dos_id=$(awk -F= '$1=="ID"{gsub(/"/,"",$2); print $2; exit}' /etc/os-release 2>/dev/null || true)
        dos_ver=$(awk -F= '$1=="VERSION_ID"{gsub(/"/,"",$2); print $2; exit}' /etc/os-release 2>/dev/null || true)
        printf '%s %s' "${dos_id:-linux}" "${dos_ver:-unknown}"
    else
        printf 'linux unknown'
    fi
}

detect_arch() {
    uname -m 2>/dev/null || printf 'unknown'
}

detect_libc() {
    getconf GNU_LIBC_VERSION 2>/dev/null || ldd --version 2>&1 | head -n 1 || printf 'unknown'
}

detect_systemd() {
    if command -v "$SYSTEMCTL" >/dev/null 2>&1; then
        printf '1'
    else
        printf '0'
    fi
}

detect_installed_version() {
    if [ -x "$BIN_PATH" ]; then
        "$BIN_PATH" build_info 2>/dev/null | awk -F': ' '$1=="build_id"{print $2; exit}' | sed 's/^v//' || true
    fi
}

panel_url_to_control_ws_url() {
    pu_raw="${1%/}"
    pu_scheme="$(printf '%s' "$pu_raw" | sed -n 's/^\([A-Za-z][A-Za-z0-9+.-]*\):\/\/.*/\1/p' | tr '[:upper:]' '[:lower:]')"
    pu_rest="${pu_raw#*://}"
    case "$pu_scheme" in
        https) printf 'wss://%s/api/zero/control/ws' "$pu_rest" ;;
        http)  printf 'ws://%s/api/zero/control/ws' "$pu_rest" ;;
        *)     printf '' ;;
    esac
}

http_get_to_file() {
    hg_url="$1"
    hg_out="$2"
    hg_auth="${3:-}"
    hg_src="${4:-}"
    if command -v curl >/dev/null 2>&1; then
        set -- -fsSL --connect-timeout 15 --max-time 180
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" -k
        [ -n "$hg_auth" ] && set -- "$@" -H "Authorization: $hg_auth"
        [ -n "$hg_src" ] && set -- "$@" -H "X-Zero-Source-Id: $hg_src"
        curl "$@" -o "$hg_out" "$hg_url"
    elif command -v wget >/dev/null 2>&1; then
        set -- -q -T 180
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" --no-check-certificate
        [ -n "$hg_auth" ] && set -- "$@" --header="Authorization: $hg_auth"
        [ -n "$hg_src" ] && set -- "$@" --header="X-Zero-Source-Id: $hg_src"
        wget "$@" -O "$hg_out" "$hg_url"
    else
        fail "neither curl nor wget is available"
    fi
}

# Posts body to URL, prints HTTP status code to stdout on curl, returns 0 on 2xx or 409.
http_post_kv_status() {
    hp_url="$1"
    hp_body="$2"
    hp_out="$3"
    hp_auth="${4:-}"
    hp_src="${5:-}"
    if command -v curl >/dev/null 2>&1; then
        set -- -sS --connect-timeout 15 --max-time 60 -X POST -H "Content-Type: text/plain; charset=utf-8" -w '%{http_code}'
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" -k
        [ -n "$hp_auth" ] && set -- "$@" -H "Authorization: $hp_auth"
        [ -n "$hp_src" ] && set -- "$@" -H "X-Zero-Source-Id: $hp_src"
        hp_code="$(curl "$@" --data-binary "$hp_body" -o "$hp_out" "$hp_url" 2>/dev/null || printf '000')"
        printf '%s' "$hp_code"
        case "$hp_code" in
            2??) return 0 ;;
            *)   return 1 ;;
        esac
    elif command -v wget >/dev/null 2>&1; then
        set -- -q -T 60 --header="Content-Type: text/plain; charset=utf-8" --post-data="$hp_body"
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" --no-check-certificate
        [ -n "$hp_auth" ] && set -- "$@" --header="Authorization: $hp_auth"
        [ -n "$hp_src" ] && set -- "$@" --header="X-Zero-Source-Id: $hp_src"
        if wget "$@" -O "$hp_out" "$hp_url"; then
            printf '200'
            return 0
        fi
        printf '000'
        return 1
    else
        fail "neither curl nor wget is available"
    fi
}

kv_get() {
    kg_file="$1"
    kg_key="$2"
    awk -F= -v k="$kg_key" '$1==k { sub(/^[^=]*=/, ""); print; exit }' "$kg_file" 2>/dev/null || true
}

json_field() {
    jf_file="$1"
    jf_key="$2"
    if [ ! -r "$jf_file" ]; then
        return 0
    fi
    (cat "$jf_file"; printf '\n') | sed -n "s/.*\"$jf_key\"[[:space:]]*:[[:space:]]*\"\\([^\"]*\\)\".*/\\1/p" | head -n 1
}

decode_b64_to_file() {
    db_b64="$1"
    db_dest="$2"
    db_mode="$3"
    if [ -z "$db_b64" ]; then
        return 1
    fi
    printf '%s' "$db_b64" | base64 -d > "$db_dest"
    chmod "$db_mode" "$db_dest"
}

json_escape() {
    printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g' | tr '\n\r\t' '   '
}

is_canonical_op_id() {
    case "${1:-}" in
        ''|0|0*|*[!0-9]*) return 1 ;;
        *) return 0 ;;
    esac
}

# Frozen contract: executor writes ONLY receipt.json inside /var/lib/zerodenet/maintenance/v1
# under handoff.lock, NEVER writes `accepted`, and NEVER overwrites a newer request or
# an already-terminal receipt for the same operation_id.
write_handoff_receipt() {
    whr_op_id="$1"
    whr_kind="$2"
    whr_state="$3"
    case "$whr_state" in
        running|succeeded|rolled_back|failed|rollback_failed) ;;
        *) warn "refusing invalid executor receipt state: $whr_state"; return 1 ;;
    esac
    ensure_handoff_v1_dir
    acquire_handoff_lock 10 || return 1

    # Guard against overwriting newer requests or reverting committed terminal receipts.
    if [ -r "$REQUEST_FILE" ]; then
        whr_req_id="$(json_field "$REQUEST_FILE" operation_id)"
        whr_req_kind="$(json_field "$REQUEST_FILE" kind)"
        if [ -n "$whr_req_id" ] && [ "$whr_req_id" != "$whr_op_id" ]; then
            release_handoff_lock
            warn "request.json already moved to operation $whr_req_id; refusing late receipt for $whr_op_id"
            return 1
        fi
        if [ -n "$whr_req_kind" ] && [ "$whr_req_kind" != "$whr_kind" ]; then
            release_handoff_lock
            warn "request.json kind mismatch ($whr_req_kind != $whr_kind)"
            return 1
        fi
    else
        # During bootstrap install (no Zero request.json yet), keep receipt inside executor dir only
        # so Zero's v1/ directory never sees an orphan receipt without request.json!
        release_handoff_lock
        whr_payload=$(printf '{"operation_id":"%s","kind":"%s","state":"%s"}\n' \
            "$(json_escape "$whr_op_id")" \
            "$(json_escape "$whr_kind")" \
            "$(json_escape "$whr_state")")
        atomic_write_file "$EXEC_DIR/bootstrap-receipt.json" 0600 "$whr_payload"
        return $?
    fi

    if [ -r "$RECEIPT_FILE" ]; then
        whr_prev_id="$(json_field "$RECEIPT_FILE" operation_id)"
        whr_prev_state="$(json_field "$RECEIPT_FILE" state)"
        if [ "$whr_prev_id" = "$whr_op_id" ]; then
            case "$whr_prev_state" in
                succeeded|rolled_back|failed|rollback_failed)
                    release_handoff_lock
                    if [ "$whr_prev_state" = "$whr_state" ]; then
                        return 0
                    fi
                    warn "refusing to overwrite terminal receipt ($whr_prev_state -> $whr_state) for operation $whr_op_id"
                    return 1
                    ;;
            esac
        fi
    fi

    whr_payload=$(printf '{"operation_id":"%s","kind":"%s","state":"%s"}\n' \
        "$(json_escape "$whr_op_id")" \
        "$(json_escape "$whr_kind")" \
        "$(json_escape "$whr_state")")
    whr_rc=0
    atomic_write_file "$RECEIPT_FILE" 0600 "$whr_payload" || whr_rc=$?
    release_handoff_lock
    return "$whr_rc"
}

# Frozen contract: binding.json is written LAST after successful deployment,
# only when no pending non-terminal operation exists; rebinding isolates old records.
write_handoff_binding() {
    whb_panel_url="$1"
    whb_source_id="$2"
    whb_ws_url="$(panel_url_to_control_ws_url "$whb_panel_url")"
    if [ -z "$whb_ws_url" ] || [ -z "$whb_source_id" ]; then
        return 0
    fi
    case "$whb_ws_url" in
        wss://*) ;;
        *)
            warn "skipping maintenance binding.json: maintenance.notify.v1 requires a canonical wss:// URL (got $whb_ws_url)"
            return 0
            ;;
    esac
    ensure_handoff_v1_dir
    acquire_handoff_lock 10 || return 1

    whb_new_payload=$(printf '{"url":"%s","source_id":"%s"}\n' \
        "$(json_escape "$whb_ws_url")" \
        "$(json_escape "$whb_source_id")")
    if [ -r "$BINDING_FILE" ]; then
        whb_old_url="$(json_field "$BINDING_FILE" url)"
        whb_old_src="$(json_field "$BINDING_FILE" source_id)"
        if [ "$whb_old_url" != "$whb_ws_url" ] || [ "$whb_old_src" != "$whb_source_id" ]; then
            # Explicit rebind: refuse if a non-terminal maintenance operation is pending.
            if [ -r "$REQUEST_FILE" ]; then
                whb_req_id="$(json_field "$REQUEST_FILE" operation_id)"
                whb_rec_id="$(json_field "$RECEIPT_FILE" operation_id)"
                whb_rec_st="$(json_field "$RECEIPT_FILE" state)"
                if [ "$whb_req_id" != "$whb_rec_id" ]; then
                    release_handoff_lock
                    warn "cannot rebind maintenance handoff while operation $whb_req_id is pending"
                    return 1
                fi
                case "$whb_rec_st" in
                    succeeded|rolled_back|failed) ;;
                    *)
                        release_handoff_lock
                        warn "cannot rebind maintenance handoff while operation $whb_req_id is in state $whb_rec_st"
                        return 1
                        ;;
                esac
            fi
            # Isolate previous binding's handoff records before writing new binding.
            rm -f "$REQUEST_FILE" "$RECEIPT_FILE"
        fi
    fi

    whb_rc=0
    atomic_write_file "$BINDING_FILE" 0600 "$whb_new_payload" || whb_rc=$?
    release_handoff_lock
    return "$whb_rc"
}

read_panel_env() {
    [ -r "$PANEL_ENV" ] || fail "missing $PANEL_ENV (re-run install or configure ZBOARD_PANEL_URL & ZBOARD_SOURCE_ID)"
    ZBOARD_PANEL_URL="$(kv_get "$PANEL_ENV" ZBOARD_PANEL_URL)"
    ZBOARD_SOURCE_ID="$(kv_get "$PANEL_ENV" ZBOARD_SOURCE_ID)"
    [ -n "$ZBOARD_PANEL_URL" ] || fail "ZBOARD_PANEL_URL missing in $PANEL_ENV"
    [ -n "$ZBOARD_SOURCE_ID" ] || fail "ZBOARD_SOURCE_ID missing in $PANEL_ENV"
}

read_connector_key() {
    [ -r "$ZERO_ENV" ] || fail "missing $ZERO_ENV"
    ZERO_PANEL_API_KEY="$(kv_get "$ZERO_ENV" ZERO_PANEL_API_KEY)"
    [ -n "$ZERO_PANEL_API_KEY" ] || fail "ZERO_PANEL_API_KEY missing in $ZERO_ENV"
}

write_panel_env() {
    wpe_url="$1"
    wpe_source="$2"
    install -d -m 0755 "$ETC_DIR"
    atomic_write_file "$PANEL_ENV" 0600 "$(printf 'ZBOARD_PANEL_URL=%s\nZBOARD_SOURCE_ID=%s\n' "$wpe_url" "$wpe_source")"
}

zero_supports_maintenance_dir() {
    zsmd_bin="${1:-$BIN_PATH}"
    if [ "${ZERO_ENABLE_MAINTENANCE_DIR:-0}" = "1" ]; then
        return 0
    fi
    if [ -x "$zsmd_bin" ]; then
        if "$zsmd_bin" --help 2>&1 | grep -q -- '--maintenance-dir'; then
            return 0
        fi
        if "$zsmd_bin" run --help 2>&1 | grep -q -- '--maintenance-dir'; then
            return 0
        fi
    fi
    return 1
}

write_maintenance_systemd_units() {
    install -d -m 0755 "$UNIT_DIR"
    ensure_handoff_v1_dir
    atomic_write_file "$MAINT_PATH_UNIT" 0644 '[Unit]
Description=Watch Zero maintenance.notify.v1 handoff request

[Path]
PathChanged=/var/lib/zerodenet/maintenance/v1/request.json
Unit=zboard-zero-maintenance.service

[Install]
WantedBy=multi-user.target
'
    atomic_write_file "$MAINT_SVC_UNIT" 0644 '[Unit]
Description=ZBoard Zero maintenance.notify.v1 handoff executor
After=network-online.target
Wants=network-online.target
ConditionPathExists=|/var/lib/zerodenet/maintenance/v1/request.json
ConditionPathExists=|/var/lib/zerodenet/executor/pending-report.env

[Service]
Type=oneshot
User=root
ExecStart=/usr/local/sbin/zboard-zero-manage process-handoff

[Install]
WantedBy=multi-user.target
'
    atomic_write_file "$MAINT_TIMER_UNIT" 0644 '[Unit]
Description=Periodic retry for pending ZBoard Zero maintenance reports and recovery

[Timer]
OnBootSec=30s
OnUnitActiveSec=60s
AccuracySec=10s
Unit=zboard-zero-maintenance.service

[Install]
WantedBy=timers.target
'
    rm -f "$LEGACY_MAINT_UNIT"
}

write_systemd_units() {
    wsu_bin="${1:-$BIN_PATH}"
    install -d -m 0755 "$UNIT_DIR"
    wsu_exec="/usr/local/bin/zero run --control-socket /run/zerodenet/control.sock /etc/zerodenet/current.json"
    if zero_supports_maintenance_dir "$wsu_bin"; then
        wsu_exec="/usr/local/bin/zero run --control-socket /run/zerodenet/control.sock --maintenance-dir /var/lib/zerodenet/maintenance/v1 /etc/zerodenet/current.json"
    fi
    atomic_write_file "$ZERO_UNIT" 0644 "$(printf '%s\n' \
        '[Unit]' \
        'Description=Zero network kernel' \
        'After=network-online.target' \
        'Wants=network-online.target' \
        '' \
        '[Service]' \
        'Type=simple' \
        'User=root' \
        'EnvironmentFile=/etc/zerodenet/zero.env' \
        'RuntimeDirectory=zerodenet' \
        'RuntimeDirectoryMode=0750' \
        "ExecStart=$wsu_exec" \
        'Restart=on-failure' \
        'RestartSec=3s' \
        'LimitNOFILE=1048576' \
        '' \
        '[Install]' \
        'WantedBy=multi-user.target')"
    write_maintenance_systemd_units
}

validate_manage_script() {
    vms_src="$1"
    [ -s "$vms_src" ] || return 1
    head -n 1 "$vms_src" | grep -q '^#!/bin/sh' || return 1
    sh -n "$vms_src" >/dev/null 2>&1 || return 1
    return 0
}

install_self_script() {
    iss_src="$1"
    install -d -m 0755 "$ROOT/usr/local/sbin"
    if [ -n "$iss_src" ] && [ -r "$iss_src" ] && [ "$iss_src" != "$MANAGE_PATH" ]; then
        if ! validate_manage_script "$iss_src"; then
            warn "refusing to install invalid manage script candidate $iss_src; preserving existing $MANAGE_PATH"
            return 1
        fi
        install -m 0755 "$iss_src" "$MANAGE_PATH.tmp.$$" || return 1
        if command -v sync >/dev/null 2>&1; then
            sync "$MANAGE_PATH.tmp.$$" 2>/dev/null || true
        fi
        mv -f "$MANAGE_PATH.tmp.$$" "$MANAGE_PATH" || { rm -f "$MANAGE_PATH.tmp.$$"; return 1; }
    fi
    return 0
}

backup_current_configuration() {
    bcc_backup="$1"
    if [ -L "$CURRENT_LINK" ]; then
        printf 'symlink\n' > "$bcc_backup/old_config_kind"
        readlink "$CURRENT_LINK" > "$bcc_backup/old_link"
    elif [ -f "$CURRENT_LINK" ]; then
        printf 'file\n' > "$bcc_backup/old_config_kind"
        cp -a "$CURRENT_LINK" "$bcc_backup/current.json"
        printf '\n' > "$bcc_backup/old_link"
    else
        printf 'missing\n' > "$bcc_backup/old_config_kind"
        printf '\n' > "$bcc_backup/old_link"
    fi
}

restore_current_configuration() {
    rcc_backup="$1"
    rcc_kind="symlink"
    if [ -f "$rcc_backup/old_config_kind" ]; then
        rcc_kind="$(cat "$rcc_backup/old_config_kind")"
    fi
    case "$rcc_kind" in
        symlink)
            rcc_old_target="$(cat "$rcc_backup/old_link" 2>/dev/null || true)"
            if [ -n "$rcc_old_target" ]; then
                atomic_symlink_replace "$rcc_old_target" "$CURRENT_LINK" || return 1
            else
                rm -f "$CURRENT_LINK"
            fi
            ;;
        file)
            cp -a "$rcc_backup/current.json" "$CURRENT_LINK.rollback"
            mv -f "$CURRENT_LINK.rollback" "$CURRENT_LINK"
            ;;
        missing)
            rm -f "$CURRENT_LINK"
            ;;
        *)
            return 1
            ;;
    esac
}

verify_zero_healthy() {
    vzh_sha="${1:-}"
    vzh_timeout="${2:-$VERIFY_TIMEOUT}"
    if [ -n "$vzh_sha" ]; then
        vzh_cur_sha="$(sha256sum "$BIN_PATH" 2>/dev/null | awk '{print $1}')"
        [ "$vzh_cur_sha" = "$vzh_sha" ] || return 1
    fi
    vzh_elapsed=0
    while [ "$vzh_elapsed" -lt "$vzh_timeout" ]; do
        if "$SYSTEMCTL" is-active --quiet zero >/dev/null 2>&1; then
            if "$BIN_PATH" status --json --socket "$CONTROL_SOCKET" >/dev/null 2>&1; then
                return 0
            fi
        fi
        sleep 1
        vzh_elapsed=$((vzh_elapsed + 1))
    done
    return 1
}

# Safe, idempotent, rollback-capable BBR manager.
# Preserves pre-existing user sysctl configurations, snapshots original runtime
# values once into /var/lib/zerodenet/bbr-backup.env, verifies real effective
# kernel values, and rolls back automatically on partial failure.
apply_bbr_sysctl() {
    require_root
    if [ "${ZERO_SKIP_PLATFORM_CHECK:-0}" != "1" ]; then
        [ "$(uname -s)" = "Linux" ] || fail "BBR is only supported on Linux"
    fi
    command -v "$SYSCTL_BIN" >/dev/null 2>&1 || {
        warn "sysctl not found; skipping BBR activation"
        return 1
    }

    bbr_cur_cc="$("$SYSCTL_BIN" -n net.ipv4.tcp_congestion_control 2>/dev/null || true)"
    bbr_cur_qdisc="$("$SYSCTL_BIN" -n net.core.default_qdisc 2>/dev/null || true)"
    bbr_target="$ROOT/etc/sysctl.d/99-zboard-bbr.conf"

    # Idempotent check: if user already configured bbr+fq elsewhere, respect it without clobbering.
    if [ "$bbr_cur_cc" = "bbr" ] && [ "$bbr_cur_qdisc" = "fq" ]; then
        log "BBR already active (qdisc=fq, congestion_control=bbr); preserving existing configuration"
        return 0
    fi

    bbr_avail="$("$SYSCTL_BIN" -n net.ipv4.tcp_available_congestion_control 2>/dev/null || true)"
    if ! printf '%s\n' "$bbr_avail" | tr ' ' '\n' | grep -qx bbr; then
        if command -v modprobe >/dev/null 2>&1; then
            modprobe tcp_bbr >/dev/null 2>&1 || true
        fi
        bbr_avail="$("$SYSCTL_BIN" -n net.ipv4.tcp_available_congestion_control 2>/dev/null || true)"
    fi
    if ! printf '%s\n' "$bbr_avail" | tr ' ' '\n' | grep -qx bbr; then
        warn "kernel does not provide tcp_bbr; skipping BBR activation"
        return 1
    fi

    # Snapshot original values once before first mutation.
    install -d -m 0755 "$VAR_DIR" "$ROOT/etc/sysctl.d"
    if [ ! -f "$BBR_BACKUP_FILE" ]; then
        bbr_had_file=0
        if [ -f "$bbr_target" ]; then
            bbr_had_file=1
            cp -a "$bbr_target" "$VAR_DIR/99-zboard-bbr.conf.orig"
        fi
        atomic_write_file "$BBR_BACKUP_FILE" 0600 "$(printf 'ORIG_CC=%s\nORIG_QDISC=%s\nHAD_MANAGED_FILE=%s\n' "$bbr_cur_cc" "$bbr_cur_qdisc" "$bbr_had_file")"
    fi

    bbr_prev_tmp=""
    if [ -f "$bbr_target" ]; then
        bbr_prev_tmp="$ROOT/etc/sysctl.d/.99-zboard-bbr.conf.prev.$$"
        cp -a "$bbr_target" "$bbr_prev_tmp"
    fi

    atomic_write_file "$bbr_target" 0644 "$(printf '%s\n' \
        '# Managed by zboard. Original values recorded in /var/lib/zerodenet/bbr-backup.env.' \
        'net.core.default_qdisc = fq' \
        'net.ipv4.tcp_congestion_control = bbr')"

    bbr_ok=1
    if ! "$SYSCTL_BIN" -w net.core.default_qdisc=fq >/dev/null 2>&1; then
        bbr_ok=0
    fi
    if [ "$bbr_ok" = "1" ] && ! "$SYSCTL_BIN" -w net.ipv4.tcp_congestion_control=bbr >/dev/null 2>&1; then
        bbr_ok=0
    fi
    if [ "$bbr_ok" = "1" ]; then
        bbr_new_cc="$("$SYSCTL_BIN" -n net.ipv4.tcp_congestion_control 2>/dev/null || true)"
        bbr_new_qdisc="$("$SYSCTL_BIN" -n net.core.default_qdisc 2>/dev/null || true)"
        if [ "$bbr_new_cc" != "bbr" ] || [ "$bbr_new_qdisc" != "fq" ]; then
            bbr_ok=0
        fi
    fi

    if [ "$bbr_ok" != "1" ]; then
        warn "BBR sysctl activation failed or did not take effect; restoring previous sysctl state"
        if [ -n "$bbr_prev_tmp" ] && [ -f "$bbr_prev_tmp" ]; then
            mv -f "$bbr_prev_tmp" "$bbr_target"
        else
            rm -f "$bbr_target"
        fi
        [ -n "$bbr_cur_qdisc" ] && "$SYSCTL_BIN" -w "net.core.default_qdisc=$bbr_cur_qdisc" >/dev/null 2>&1 || true
        [ -n "$bbr_cur_cc" ] && "$SYSCTL_BIN" -w "net.ipv4.tcp_congestion_control=$bbr_cur_cc" >/dev/null 2>&1 || true
        return 1
    fi

    rm -f "$bbr_prev_tmp" 2>/dev/null || true
    log "BBR verified active (qdisc=fq, congestion_control=bbr)"
    return 0
}

# Core atomic staged installer/upgrader shared by bootstrap install, SSH install,
# and frozen maintenance.notify.v1 reverse upgrades.
activate_staged_generation() {
    act_stage="$1"
    act_op_id="$2"
    act_expected_sha="$3"
    act_panel_url="${4:-}"
    act_source_id="${5:-}"
    act_verify_timeout="${6:-$VERIFY_TIMEOUT}"

    act_generation="$GEN_DIR/$act_op_id.json"
    act_backup="$BACKUP_ROOT/$act_op_id"
    act_stage_rec="$EXEC_DIR/stage-$act_op_id.env"

    act_actual_sha="$(sha256sum "$act_stage/zero" 2>/dev/null | awk '{print $1}')"
    if [ "$act_actual_sha" != "$act_expected_sha" ]; then
        warn "binary SHA-256 mismatch (got ${act_actual_sha:-missing}, expected $act_expected_sha)"
        return 1
    fi
    chmod 0755 "$act_stage/zero" || return 1

    if [ -r "$act_stage/zero.env" ]; then
        set -a
        # shellcheck disable=SC1090
        . "$act_stage/zero.env"
        set +a
    elif [ -r "$ZERO_ENV" ]; then
        set -a
        # shellcheck disable=SC1090
        . "$ZERO_ENV"
        set +a
    fi

    if ! "$act_stage/zero" build_info >/dev/null; then
        warn "staged zero binary failed build_info preflight"
        return 1
    fi
    if ! "$act_stage/zero" validate "$act_stage/runtime.json" >/dev/null; then
        printf 'ZBOARD_CONFIG_VALIDATION_REJECTED_CURRENT_UNCHANGED\n' >&2
        return 1
    fi

    install -d -m 0755 "$ROOT/usr/local/bin" "$GEN_DIR" "$BACKUP_ROOT" "$ROOT/usr/local/sbin" || return 1
    ensure_handoff_v1_dir
    acquire_lock_file "$PUB_LOCK" 9 20 || {
        warn "failed to acquire publication lock $PUB_LOCK"
        return 1
    }

    # Crash-recovery guard:
    # - If interrupted during rollback (`STAGE=rolling_back`), resume rollback directly.
    # - If interrupted after binary swap (`STAGE=switched`), verify live health rather than switching twice!
    if [ -r "$act_stage_rec" ]; then
        act_prev_stage="$(kv_get "$act_stage_rec" STAGE)"
        act_prev_sha="$(kv_get "$act_stage_rec" TARGET_SHA)"
        if [ "$act_prev_stage" = "rolling_back" ]; then
            log "resuming interrupted rollback for operation $act_op_id"
            if rollback_generation_unlocked "$act_op_id"; then
                rm -f "$act_stage_rec"
                release_lock_file "$PUB_LOCK" 9
                printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
                return 2
            fi
            rm -f "$act_stage_rec"
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
            return 3
        fi
        if [ "$act_prev_stage" = "switched" ] && [ "$act_prev_sha" = "$act_expected_sha" ]; then
            log "resuming post-switch verification for operation $act_op_id without repeating binary swap"
            if verify_zero_healthy "$act_expected_sha" "$act_verify_timeout"; then
                if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
                    write_handoff_binding "$act_panel_url" "$act_source_id" || true
                fi
                rm -f "$act_stage_rec"
                printf '%s\n' "$act_op_id" > "$BACKUP_ROOT/latest"
                release_lock_file "$PUB_LOCK" 9
                printf 'ZBOARD_KERNEL_ACTIVATED=1\n'
                return 0
            fi
            warn "resumed operation $act_op_id is unhealthy; attempting automatic rollback"
            atomic_write_file "$act_stage_rec" 0600 "$(printf 'STAGE=rolling_back\nTARGET_SHA=%s\n' "$act_expected_sha")" || true
            if rollback_generation_unlocked "$act_op_id"; then
                rm -f "$act_stage_rec"
                release_lock_file "$PUB_LOCK" 9
                printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
                return 2
            fi
            rm -f "$act_stage_rec"
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
            return 3
        fi
    fi

    # Never overwrite an already-created pre-switch backup for the same operation_id.
    if [ ! -f "$act_backup/had_bin" ]; then
        install -d -m 0700 "$act_backup"
        act_had_bin=0; act_had_env=0; act_had_service=0; act_had_manage=0; act_old_active=0; act_old_enabled=0
        backup_current_configuration "$act_backup"
        if [ -f "$BIN_PATH" ]; then cp -a "$BIN_PATH" "$act_backup/zero"; act_had_bin=1; fi
        if [ -f "$ZERO_ENV" ]; then cp -a "$ZERO_ENV" "$act_backup/zero.env"; act_had_env=1; fi
        if [ -f "$ZERO_UNIT" ]; then cp -a "$ZERO_UNIT" "$act_backup/zero.service"; act_had_service=1; fi
        if [ -f "$MANAGE_PATH" ]; then cp -a "$MANAGE_PATH" "$act_backup/zboard-zero-manage"; act_had_manage=1; fi
        if "$SYSTEMCTL" is-active --quiet zero >/dev/null 2>&1; then act_old_active=1; fi
        if "$SYSTEMCTL" is-enabled --quiet zero >/dev/null 2>&1; then act_old_enabled=1; fi
        printf '%s\n' "$act_had_bin" > "$act_backup/had_bin"
        printf '%s\n' "$act_had_env" > "$act_backup/had_env"
        printf '%s\n' "$act_had_service" > "$act_backup/had_service"
        printf '%s\n' "$act_had_manage" > "$act_backup/had_manage"
        printf '%s\n' "$act_old_active" > "$act_backup/old_active"
        printf '%s\n' "$act_old_enabled" > "$act_backup/old_enabled"
    fi

    # Event-state ownership isolation (preserve on same panel+source, isolate on foreign owner).
    if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
        act_owner_hash="$(printf '["%s/api/zero/events","%s"]' "${act_panel_url%/}" "$act_source_id" | sha256sum | awk '{print $1}')"
        if [ -f "$EVENT_OWNER_FILE" ] && [ "$(cat "$EVENT_OWNER_FILE")" != "$act_owner_hash" ]; then
            cp -p "$EVENT_OWNER_FILE" "$act_backup/event-state.owner"
            if [ -f "$EVENT_OUTBOX" ]; then
                if [ -x "$act_stage/cleanup-zero-node.sh" ]; then
                    sh "$act_stage/cleanup-zero-node.sh" stop --yes >/dev/null 2>&1 || "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
                else
                    "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
                fi
                mv "$EVENT_OUTBOX" "$act_backup/event-state.outbox"
            fi
        fi
        atomic_write_file "$EVENT_OWNER_FILE" 0600 "$(printf '%s\n' "$act_owner_hash")"
    fi

    install -m 0755 "$act_stage/zero" "$BIN_PATH.next"
    mv -f "$BIN_PATH.next" "$BIN_PATH"
    install -m 0600 "$act_stage/runtime.json" "$act_generation"
    if [ -f "$act_stage/zero.env" ]; then
        install -m 0600 "$act_stage/zero.env" "$ZERO_ENV"
    fi
    write_systemd_units "$BIN_PATH"
    if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
        write_panel_env "$act_panel_url" "$act_source_id"
    fi
    if [ -f "$act_stage/cleanup-zero-node.sh" ]; then
        install -m 0755 "$act_stage/cleanup-zero-node.sh" "$CLEANUP_PATH"
    fi
    if [ -f "$act_stage/zero-node-manage.sh" ]; then
        if validate_manage_script "$act_stage/zero-node-manage.sh"; then
            install -m 0755 "$act_stage/zero-node-manage.sh" "$MANAGE_PATH.tmp.$$"
            if command -v sync >/dev/null 2>&1; then
                sync "$MANAGE_PATH.tmp.$$" 2>/dev/null || true
            fi
            mv -f "$MANAGE_PATH.tmp.$$" "$MANAGE_PATH"
        else
            warn "staged zero-node-manage.sh failed syntax validation; preserving existing $MANAGE_PATH"
        fi
    fi

    atomic_symlink_replace "$act_generation" "$CURRENT_LINK"
    atomic_write_file "$act_stage_rec" 0600 "$(printf 'STAGE=switched\nTARGET_SHA=%s\n' "$act_expected_sha")"

    "$SYSTEMCTL" daemon-reload
    "$SYSTEMCTL" enable zero >/dev/null 2>&1 || true
    "$SYSTEMCTL" enable --now zboard-zero-maintenance.path >/dev/null 2>&1 || "$SYSTEMCTL" enable zboard-zero-maintenance.path >/dev/null 2>&1 || true
    "$SYSTEMCTL" enable zboard-zero-maintenance.service >/dev/null 2>&1 || true
    "$SYSTEMCTL" enable --now zboard-zero-maintenance.timer >/dev/null 2>&1 || "$SYSTEMCTL" enable zboard-zero-maintenance.timer >/dev/null 2>&1 || true

    if ! "$SYSTEMCTL" restart zero || ! verify_zero_healthy "$act_expected_sha" "$act_verify_timeout"; then
        warn "new Zero generation failed health verification; attempting automatic rollback"
        atomic_write_file "$act_stage_rec" 0600 "$(printf 'STAGE=rolling_back\nTARGET_SHA=%s\n' "$act_expected_sha")" || true
        if rollback_generation_unlocked "$act_op_id"; then
            rm -f "$act_stage_rec"
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
            return 2
        fi
        rm -f "$act_stage_rec"
        release_lock_file "$PUB_LOCK" 9
        printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
        return 3
    fi

    # Frozen contract: write binding.json LAST after deployment succeeds!
    if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
        write_handoff_binding "$act_panel_url" "$act_source_id" || warn "failed to update maintenance binding.json"
    fi
    rm -f "$act_stage_rec"
    printf '%s\n' "$act_op_id" > "$BACKUP_ROOT/latest"
    release_lock_file "$PUB_LOCK" 9
    printf 'ZBOARD_KERNEL_ACTIVATED=1\n'
    return 0
}

rollback_generation_unlocked() {
    rb_op_id="$1"
    if [ "$rb_op_id" = "latest" ]; then
        [ -r "$BACKUP_ROOT/latest" ] || return 1
        rb_op_id="$(cat "$BACKUP_ROOT/latest")"
    fi
    rb_backup="$BACKUP_ROOT/$rb_op_id"
    rb_generation="$GEN_DIR/$rb_op_id.json"
    [ -d "$rb_backup" ] || return 1
    for rb_key in had_bin had_env had_service old_active old_enabled old_link; do
        [ -f "$rb_backup/$rb_key" ] || return 1
    done
    rb_had_bin="$(cat "$rb_backup/had_bin")"
    rb_had_env="$(cat "$rb_backup/had_env")"
    rb_had_service="$(cat "$rb_backup/had_service")"
    rb_old_active="$(cat "$rb_backup/old_active")"
    rb_old_enabled="$(cat "$rb_backup/old_enabled")"
    case "$rb_had_bin$rb_had_env$rb_had_service$rb_old_active$rb_old_enabled" in
        *[!01]*) return 1 ;;
    esac

    if [ "$rb_had_bin" = "1" ]; then
        install -m 0755 "$rb_backup/zero" "$BIN_PATH.rollback"
        mv -f "$BIN_PATH.rollback" "$BIN_PATH"
    else
        rm -f "$BIN_PATH"
    fi
    restore_current_configuration "$rb_backup" || return 1
    if [ "$rb_had_env" = "1" ]; then
        cp -a "$rb_backup/zero.env" "$ZERO_ENV"
    else
        rm -f "$ZERO_ENV"
    fi
    if [ "$rb_had_service" = "1" ]; then
        cp -a "$rb_backup/zero.service" "$ZERO_UNIT"
    else
        rm -f "$ZERO_UNIT"
    fi
    if [ -f "$rb_backup/had_manage" ] && [ "$(cat "$rb_backup/had_manage")" = "1" ] && [ -f "$rb_backup/zboard-zero-manage" ]; then
        if validate_manage_script "$rb_backup/zboard-zero-manage"; then
            install -m 0755 "$rb_backup/zboard-zero-manage" "$MANAGE_PATH.rollback"
            mv -f "$MANAGE_PATH.rollback" "$MANAGE_PATH"
        fi
    fi
    if [ -f "$rb_backup/event-state.outbox" ]; then
        "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
        mv "$rb_backup/event-state.outbox" "$EVENT_OUTBOX"
    fi
    if [ -f "$rb_backup/event-state.owner" ]; then
        cp -p "$rb_backup/event-state.owner" "$EVENT_OWNER_FILE"
    fi
    rm -f "$rb_generation"
    "$SYSTEMCTL" daemon-reload >/dev/null 2>&1 || true
    if [ "$rb_old_enabled" = "1" ]; then
        "$SYSTEMCTL" enable zero >/dev/null 2>&1 || true
    else
        "$SYSTEMCTL" disable zero >/dev/null 2>&1 || true
    fi
    if [ "$rb_old_active" = "1" ]; then
        "$SYSTEMCTL" restart zero || return 1
        verify_zero_healthy "" "$VERIFY_TIMEOUT" || return 1
    else
        "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
    fi
    return 0
}

cmd_rollback() {
    require_root
    op_id="${1:-latest}"
    install -d -m 0755 "$VAR_DIR"
    acquire_lock_file "$PUB_LOCK" 9 20 || fail "failed to acquire publication lock $PUB_LOCK"
    if ! rollback_generation_unlocked "$op_id"; then
        release_lock_file "$PUB_LOCK" 9
        fail "rollback for operation $op_id failed"
    fi
    release_lock_file "$PUB_LOCK" 9
    # If host was locked in rollback_failed and rollback restored healthy Zero,
    # also unlock the local handoff receipt so Zero accepts subsequent operations.
    if [ -r "$RECEIPT_FILE" ] && [ "$(json_field "$RECEIPT_FILE" state)" = "rollback_failed" ]; then
        clear_rollback_failed_receipt_if_healthy "" "rollback:$op_id" || true
    fi
    printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
}

# Host-side closed-loop manual recovery confirmation for `rollback_failed`.
# Verifies Zero is actually active and passing IPC health checks, then atomically
# transitions `receipt.json` from `rollback_failed` -> `rolled_back` under short
# `handoff.lock` while recording an immutable local repair audit log.
clear_rollback_failed_receipt_if_healthy() {
    crf_expected_op="${1:-}"
    crf_reason="${2:-manual_repair_confirm}"
    verify_zero_healthy "" 5 || {
        warn "Zero is not currently active and healthy; refusing to clear rollback_failed lock"
        return 1
    }
    ensure_handoff_v1_dir
    acquire_handoff_lock 10 || return 1
    if [ ! -r "$REQUEST_FILE" ] || [ ! -r "$RECEIPT_FILE" ]; then
        release_handoff_lock
        return 0
    fi
    crf_req_id="$(json_field "$REQUEST_FILE" operation_id)"
    crf_req_kind="$(json_field "$REQUEST_FILE" kind)"
    crf_rec_id="$(json_field "$RECEIPT_FILE" operation_id)"
    crf_rec_state="$(json_field "$RECEIPT_FILE" state)"
    if [ -n "$crf_expected_op" ] && [ "$crf_rec_id" != "$crf_expected_op" ]; then
        release_handoff_lock
        warn "receipt.json operation_id ($crf_rec_id) does not match requested operation ($crf_expected_op)"
        return 1
    fi
    if [ "$crf_rec_state" != "rollback_failed" ]; then
        release_handoff_lock
        log "maintenance receipt is already in state '$crf_rec_state' (not locked in rollback_failed)"
        return 0
    fi
    if [ "$crf_req_id" != "$crf_rec_id" ]; then
        release_handoff_lock
        warn "request.json ($crf_req_id) and receipt.json ($crf_rec_id) mismatch; refusing unlock"
        return 1
    fi
    [ -n "$crf_req_kind" ] || crf_req_kind="kernel_update"
    crf_payload=$(printf '{"operation_id":"%s","kind":"%s","state":"rolled_back"}\n' \
        "$(json_escape "$crf_rec_id")" \
        "$(json_escape "$crf_req_kind")")
    crf_rc=0
    atomic_write_file "$RECEIPT_FILE" 0600 "$crf_payload" || crf_rc=$?
    release_handoff_lock
    if [ "$crf_rc" != "0" ]; then
        warn "failed to persist unlocked receipt.json"
        return 1
    fi
    printf '%s operation_id=%s prev=rollback_failed next=rolled_back reason=%s version=%s\n' \
        "$(date -u '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || printf unknown)" \
        "$crf_rec_id" "$crf_reason" "$(detect_installed_version)" >> "$EXEC_DIR/repair-audit.log" 2>/dev/null || true
    log "cleared local rollback_failed lock for operation $crf_rec_id -> rolled_back (Zero verified healthy)"
    return 0
}

cmd_repair_confirm() {
    require_root
    crf_target_op="${1:-}"
    if ! clear_rollback_failed_receipt_if_healthy "$crf_target_op" "repair-confirm"; then
        fail "repair-confirm failed: ensure Zero is active and healthy before clearing rollback_failed lock"
    fi
    printf 'ZBOARD_REPAIR_CONFIRMED=1\n'
}

cmd_start() {
    require_root
    "$SYSTEMCTL" start zero
    verify_zero_healthy "" "$VERIFY_TIMEOUT" || fail "Zero started but failed health verification"
    log "Zero service started and healthy"
}

cmd_stop() {
    require_root
    "$SYSTEMCTL" stop zero
    log "Zero service stopped (note: a stopped kernel cannot be woken via reverse control link; use SSH or local host to start)"
}

cmd_restart() {
    require_root
    "$SYSTEMCTL" restart zero
    verify_zero_healthy "" "$VERIFY_TIMEOUT" || fail "Zero restarted but failed health verification"
    log "Zero service restarted and healthy"
}

cmd_uninstall() {
    require_root
    if [ "${1:-}" != "--yes" ]; then
        fail "uninstall requires explicit --yes confirmation"
    fi
    "$SYSTEMCTL" disable --now zboard-zero-maintenance.timer >/dev/null 2>&1 || true
    "$SYSTEMCTL" disable --now zboard-zero-maintenance.path >/dev/null 2>&1 || true
    "$SYSTEMCTL" disable --now zboard-zero-maintenance.service >/dev/null 2>&1 || true
    "$SYSTEMCTL" disable --now zero >/dev/null 2>&1 || true
    rm -f "$ZERO_UNIT" "$MAINT_PATH_UNIT" "$MAINT_SVC_UNIT" "$MAINT_TIMER_UNIT" "$LEGACY_MAINT_UNIT"
    "$SYSTEMCTL" daemon-reload >/dev/null 2>&1 || true
    rm -f "$BIN_PATH" "$CURRENT_LINK" "$ZERO_ENV" "$PANEL_ENV"
    rm -rf "$GEN_DIR" "$MAINT_ROOT" "$EXEC_DIR" "$BACKUP_ROOT" "$EVENT_OUTBOX" "$EVENT_OWNER_FILE" "$PUB_LOCK"
    log "Zero runtime, configuration, and maintenance state removed (original BBR backup retained at $BBR_BACKUP_FILE if present)"
}

cmd_version() {
    v_sha=""
    if [ -r "$0" ]; then
        v_sha="$(sha256sum "$0" 2>/dev/null | awk '{print $1}' || true)"
    fi
    printf 'version=%s\nsha256=%s\n' "$ZBOARD_MANAGE_SCRIPT_VERSION" "$v_sha"
}

persist_pending_report() {
    ppr_op_id="$1"
    ppr_status="$2"
    ppr_msg="$3"
    ppr_err="$4"
    ppr_os="$5"
    ppr_arch="$6"
    ppr_libc="$7"
    ppr_ver="$8"
    ppr_sha="$9"
    shift 9
    ppr_cfg_sha="$1"
    ensure_handoff_v1_dir
    ppr_content=$(printf 'OP_ID=%s\nSTATUS=%s\nMESSAGE=%s\nERROR=%s\nPLATFORM_OS=%s\nARCHITECTURE=%s\nLIBC=%s\nINSTALLED_VERSION=%s\nINSTALLED_SHA256=%s\nAPPLIED_CONFIG_SHA256=%s\n' \
        "$ppr_op_id" \
        "$ppr_status" \
        "$(printf '%s' "$ppr_msg" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ppr_err" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ppr_os" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ppr_arch" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ppr_libc" | tr '\n\r' '  ')" \
        "$ppr_ver" \
        "$ppr_sha" \
        "$ppr_cfg_sha")
    atomic_write_file "$PENDING_REPORT_FILE" 0600 "$ppr_content"
}

# Returns: 0 on 2xx delivered, 2 on 409/422 terminal rejection (caller archives evidence), 1 on transient failure.
deliver_report_payload() {
    drp_panel_url="$1"
    drp_source_id="$2"
    drp_api_key="$3"
    drp_op_id="$4"
    drp_body="$5"
    drp_tmp="$(mktemp)"
    drp_code="$(http_post_kv_status "${drp_panel_url%/}/api/zero/maintenance/operations/$drp_op_id/report" "$drp_body" "$drp_tmp" "Bearer $drp_api_key" "$drp_source_id" || true)"
    drp_resp=""
    if [ -r "$drp_tmp" ]; then
        drp_resp="$(head -c 512 "$drp_tmp" 2>/dev/null | tr '\n\r' '  ' || true)"
    fi
    rm -f "$drp_tmp"
    case "$drp_code" in
        2??) return 0 ;;
        409|422)
            ensure_handoff_v1_dir
            drp_archive="$EXEC_DIR/rejected-report-${drp_op_id}.env"
            atomic_write_file "$drp_archive" 0600 "$(printf 'HTTP_STATUS=%s\nRESPONSE=%s\n%s\n' "$drp_code" "$drp_resp" "$drp_body")" || true
            warn "panel returned HTTP $drp_code for operation $drp_op_id report; preserved evidence at $drp_archive"
            return 2
            ;;
        *) return 1 ;;
    esac
}

# Durable HTTPS report sender: for terminal states, persists pending-report.env
# FIRST so network outages or panel restarts never drop the final report.
report_operation_status() {
    ros_panel_url="$1"
    ros_source_id="$2"
    ros_api_key="$3"
    ros_op_id="$4"
    ros_status="$5"
    ros_message="${6:-}"
    ros_err="${7:-}"

    ros_ver="$(detect_installed_version)"
    ros_sha=""
    ros_cfg_sha=""
    if [ -r "$BIN_PATH" ]; then
        ros_sha=$(sha256sum "$BIN_PATH" 2>/dev/null | awk '{print $1}' || true)
    fi
    if [ -r "$CURRENT_LINK" ]; then
        ros_cfg_sha=$(sha256sum "$CURRENT_LINK" 2>/dev/null | awk '{print $1}' || true)
    fi
    ros_os="$(detect_os)"
    ros_arch="$(detect_arch)"
    ros_libc="$(detect_libc)"

    case "$ros_status" in
        succeeded|rolled_back|failed|rollback_failed)
            persist_pending_report "$ros_op_id" "$ros_status" "$ros_message" "$ros_err" "$ros_os" "$ros_arch" "$ros_libc" "$ros_ver" "$ros_sha" "$ros_cfg_sha" || warn "failed to persist pending-report.env for operation $ros_op_id"
            ;;
    esac

    ros_body=$(printf 'status=%s\nmessage=%s\nerror=%s\nplatform_os=%s\narchitecture=%s\nlibc=%s\ninstalled_version=%s\ninstalled_sha256=%s\napplied_config_sha256=%s\n' \
        "$ros_status" \
        "$(printf '%s' "$ros_message" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ros_err" | tr '\n\r' '  ')" \
        "$ros_os" \
        "$ros_arch" \
        "$ros_libc" \
        "$ros_ver" \
        "$ros_sha" \
        "$ros_cfg_sha")

    ros_rc=0
    deliver_report_payload "$ros_panel_url" "$ros_source_id" "$ros_api_key" "$ros_op_id" "$ros_body" || ros_rc=$?
    if [ "$ros_rc" = "0" ] || [ "$ros_rc" = "2" ]; then
        case "$ros_status" in
            succeeded|rolled_back|failed|rollback_failed)
                rm -f "$PENDING_REPORT_FILE"
                ;;
        esac
        return 0
    fi
    return 1
}

flush_pending_reports_unlocked() {
    [ -r "$PENDING_REPORT_FILE" ] || return 0
    [ -r "$PANEL_ENV" ] && [ -r "$ZERO_ENV" ] || return 1
    read_panel_env
    read_connector_key
    fpr_op_id="$(kv_get "$PENDING_REPORT_FILE" OP_ID)"
    fpr_status="$(kv_get "$PENDING_REPORT_FILE" STATUS)"
    [ -n "$fpr_op_id" ] && [ -n "$fpr_status" ] || { rm -f "$PENDING_REPORT_FILE"; return 0; }
    fpr_body=$(printf 'status=%s\nmessage=%s\nerror=%s\nplatform_os=%s\narchitecture=%s\nlibc=%s\ninstalled_version=%s\ninstalled_sha256=%s\napplied_config_sha256=%s\n' \
        "$fpr_status" \
        "$(kv_get "$PENDING_REPORT_FILE" MESSAGE)" \
        "$(kv_get "$PENDING_REPORT_FILE" ERROR)" \
        "$(kv_get "$PENDING_REPORT_FILE" PLATFORM_OS)" \
        "$(kv_get "$PENDING_REPORT_FILE" ARCHITECTURE)" \
        "$(kv_get "$PENDING_REPORT_FILE" LIBC)" \
        "$(kv_get "$PENDING_REPORT_FILE" INSTALLED_VERSION)" \
        "$(kv_get "$PENDING_REPORT_FILE" INSTALLED_SHA256)" \
        "$(kv_get "$PENDING_REPORT_FILE" APPLIED_CONFIG_SHA256)")
    fpr_rc=0
    deliver_report_payload "$ZBOARD_PANEL_URL" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$fpr_op_id" "$fpr_body" || fpr_rc=$?
    if [ "$fpr_rc" = "0" ] || [ "$fpr_rc" = "2" ]; then
        rm -f "$PENDING_REPORT_FILE"
        log "flushed pending maintenance report for operation $fpr_op_id ($fpr_status, rc=$fpr_rc)"
        return 0
    fi
    warn "pending maintenance report for operation $fpr_op_id still awaiting panel connectivity"
    return 1
}

cmd_flush_reports() {
    require_root
    ensure_handoff_v1_dir
    acquire_lock_file "$EXEC_LOCK" 8 30 || fail "failed to acquire executor lock $EXEC_LOCK"
    trap 'release_lock_file "$EXEC_LOCK" 8' EXIT
    flush_pending_reports_unlocked
}

cmd_install() {
    require_root
    require_linux_x86_64

    panel_url=""
    node_id=""
    bootstrap_token="${ZBOARD_BOOTSTRAP_TOKEN:-}"
    stage_dir=""
    operation_id=""
    expected_sha=""
    source_id=""
    enable_bbr="0"
    self_script="$0"

    while [ $# -gt 0 ]; do
        case "$1" in
            --panel-url) panel_url="$2"; shift 2 ;;
            --node-id) node_id="$2"; shift 2 ;;
            --bootstrap-token) bootstrap_token="$2"; shift 2 ;;
            --stage-dir) stage_dir="$2"; shift 2 ;;
            --operation-id) operation_id="$2"; shift 2 ;;
            --expected-sha) expected_sha="$2"; shift 2 ;;
            --source-id) source_id="$2"; shift 2 ;;
            --enable-bbr) enable_bbr="1"; shift ;;
            --self-script) self_script="$2"; shift 2 ;;
            *) fail "unknown install option: $1" ;;
        esac
    done

    # Mode A: Pre-staged local/SSH installation (unified with KernelInstaller).
    if [ -n "$stage_dir" ]; then
        [ -n "$operation_id" ] || fail "--operation-id is required with --stage-dir"
        [ -n "$expected_sha" ] || fail "--expected-sha is required with --stage-dir"
        install_self_script "$self_script"
        if [ -r "$stage_dir/panel.env" ]; then
            [ -n "$panel_url" ] || panel_url="$(kv_get "$stage_dir/panel.env" ZBOARD_PANEL_URL)"
            [ -n "$source_id" ] || source_id="$(kv_get "$stage_dir/panel.env" ZBOARD_SOURCE_ID)"
        fi
        activate_staged_generation "$stage_dir" "$operation_id" "$expected_sha" "$panel_url" "$source_id" "$VERIFY_TIMEOUT"
        if [ "$enable_bbr" = "1" ]; then
            apply_bbr_sysctl || true
        fi
        return 0
    fi

    # Mode B: One-line panel bootstrap installation (SSH-free).
    [ -n "$panel_url" ] || fail "--panel-url is required"
    [ -n "$bootstrap_token" ] || fail "--bootstrap-token or ZBOARD_BOOTSTRAP_TOKEN is required"
    panel_url="${panel_url%/}"

    stage="$(mktemp -d "${TMPDIR:-/tmp}/zboard-zero-bootstrap.XXXXXX")"
    chmod 0700 "$stage"
    trap 'rm -rf "$stage"' EXIT

    log "detecting host environment..."
    host_os="$(detect_os)"
    host_arch="$(detect_arch)"
    host_libc="$(detect_libc)"
    host_systemd="$(detect_systemd)"
    [ "$host_systemd" = "1" ] || fail "systemd is required for managed Zero installation"

    log "redeeming temporary bootstrap token with $panel_url..."
    redeem_req=$(printf 'node_id=%s\nplatform_os=%s\narchitecture=%s\nlibc=%s\nsystemd=%s\n' \
        "$node_id" "$host_os" "$host_arch" "$host_libc" "$host_systemd")
    if ! http_post_kv_status "$panel_url/api/zero/bootstrap/redeem?format=env" "$redeem_req" "$stage/bundle.env" "Bearer $bootstrap_token" "" >/dev/null; then
        fail "failed to redeem bootstrap token (expired, already used, or panel unreachable)"
    fi
    unset bootstrap_token ZBOARD_BOOTSTRAP_TOKEN || true

    op_id="$(kv_get "$stage/bundle.env" OPERATION_ID)"
    source_id="$(kv_get "$stage/bundle.env" SOURCE_ID)"
    version="$(kv_get "$stage/bundle.env" VERSION)"
    artifact_url="$(kv_get "$stage/bundle.env" ARTIFACT_URL)"
    artifact_sha="$(kv_get "$stage/bundle.env" ARTIFACT_SHA256)"
    connector_key="$(kv_get "$stage/bundle.env" CONNECTOR_KEY)"
    bundle_bbr="$(kv_get "$stage/bundle.env" ENABLE_BBR)"
    runtime_b64="$(kv_get "$stage/bundle.env" RUNTIME_CONFIG_B64)"
    cleanup_b64="$(kv_get "$stage/bundle.env" CLEANUP_SCRIPT_B64)"
    manage_b64="$(kv_get "$stage/bundle.env" MANAGE_SCRIPT_B64)"
    rm -f "$stage/bundle.env"

    [ -n "$op_id" ] && [ -n "$source_id" ] && [ -n "$artifact_url" ] && [ -n "$artifact_sha" ] && [ -n "$connector_key" ] \
        || fail "bootstrap bundle from panel was incomplete"
    [ "$bundle_bbr" = "1" ] && enable_bbr="1"

    decode_b64_to_file "$runtime_b64" "$stage/runtime.json" 0600 || fail "invalid runtime configuration in bootstrap bundle"
    if [ -n "$cleanup_b64" ]; then
        decode_b64_to_file "$cleanup_b64" "$stage/cleanup-zero-node.sh" 0700 || true
    fi
    if [ -n "$manage_b64" ]; then
        decode_b64_to_file "$manage_b64" "$stage/zero-node-manage.sh" 0755 || true
    elif [ -r "$self_script" ]; then
        cp "$self_script" "$stage/zero-node-manage.sh"
        chmod 0755 "$stage/zero-node-manage.sh"
    fi
    printf 'ZERO_PANEL_API_KEY=%s\n' "$connector_key" > "$stage/zero.env"
    chmod 0600 "$stage/zero.env"

    write_handoff_receipt "$op_id" "kernel_update" "running" || true
    report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "running" "downloading Zero $version" || true

    log "downloading Zero $version ($artifact_sha)..."
    if ! http_get_to_file "$artifact_url" "$stage/zero" "Bearer $connector_key" "$source_id"; then
        write_handoff_receipt "$op_id" "kernel_update" "failed" || true
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "failed" "" "failed to download Zero artifact" || true
        fail "failed to download Zero artifact"
    fi

    log "installing and activating Zero $version..."
    rc=0
    activate_staged_generation "$stage" "$op_id" "$artifact_sha" "$panel_url" "$source_id" "$VERIFY_TIMEOUT" || rc=$?
    if [ "$rc" = "0" ]; then
        if [ "$enable_bbr" = "1" ]; then
            apply_bbr_sysctl || true
        fi
        write_handoff_receipt "$op_id" "kernel_update" "succeeded" || true
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "succeeded" "Zero $version installed and healthy" || true
        log "Zero $version is running and connected to $panel_url (source_id=$source_id)"
        return 0
    elif [ "$rc" = "2" ]; then
        write_handoff_receipt "$op_id" "kernel_update" "rolled_back" || true
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "rolled_back" "health check failed; previous generation restored" "new Zero failed health check" || true
        fail "Zero $version failed health check; previous generation was restored"
    elif [ "$rc" = "3" ]; then
        write_handoff_receipt "$op_id" "kernel_update" "rollback_failed" || true
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "rollback_failed" "" "activation failed and rollback did not restore healthy Zero" || true
        fail "Zero $version activation failed and automatic rollback failed"
    else
        write_handoff_receipt "$op_id" "kernel_update" "failed" || true
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "failed" "" "validation or preflight failed before switching runtime" || true
        fail "Zero $version preflight/validation failed; current runtime untouched"
    fi
}

cmd_maintain_unlocked() {
    op_id="${1:-}"
    kind="${2:-kernel_update}"
    is_canonical_op_id "$op_id" || fail "operation_id must be a canonical positive decimal integer"
    [ "$kind" = "kernel_update" ] || fail "unsupported maintenance kind: $kind"

    # Idempotency guard against existing receipt.json for the exact same operation_id.
    if [ -r "$RECEIPT_FILE" ] && [ "$(json_field "$RECEIPT_FILE" operation_id)" = "$op_id" ]; then
        prev_state="$(json_field "$RECEIPT_FILE" state)"
        case "$prev_state" in
            succeeded|rolled_back|failed|rollback_failed)
                log "operation $op_id already reached terminal state ($prev_state); skipping duplicate execution"
                flush_pending_reports_unlocked || true
                return 0
                ;;
        esac
    fi

    read_panel_env
    read_connector_key
    panel_url="${ZBOARD_PANEL_URL%/}"

    # Verify binding.json matches panel.env before producing any side effect.
    if [ -r "$BINDING_FILE" ]; then
        bind_url="$(json_field "$BINDING_FILE" url)"
        bind_src="$(json_field "$BINDING_FILE" source_id)"
        want_ws="$(panel_url_to_control_ws_url "$panel_url")"
        if [ -n "$bind_url" ] && [ "$bind_url" != "$want_ws" ]; then
            fail "binding.json URL ($bind_url) does not match panel.env ($want_ws)"
        fi
        if [ -n "$bind_src" ] && [ "$bind_src" != "$ZBOARD_SOURCE_ID" ]; then
            fail "binding.json source_id ($bind_src) does not match panel.env ($ZBOARD_SOURCE_ID)"
        fi
    fi

    # Frozen contract: persist `running` to receipt.json BEFORE any side effect!
    if ! write_handoff_receipt "$op_id" "$kind" "running"; then
        warn "unable to transition receipt.json to running for operation $op_id"
        return 1
    fi
    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "fetching maintenance plan" || true

    stage="$(mktemp -d "${TMPDIR:-/tmp}/zboard-zero-maint.XXXXXX")"
    chmod 0700 "$stage"

    if ! http_get_to_file "$panel_url/api/zero/maintenance/operations/$op_id/plan?format=env" "$stage/plan.env" "Bearer $ZERO_PANEL_API_KEY" "$ZBOARD_SOURCE_ID"; then
        rm -rf "$stage"
        write_handoff_receipt "$op_id" "$kind" "failed" || true
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "failed to fetch maintenance plan from ZBoard" || true
        return 1
    fi

    action="$(kv_get "$stage/plan.env" ACTION)"
    version="$(kv_get "$stage/plan.env" DESIRED_VERSION)"
    desired_sha="$(kv_get "$stage/plan.env" DESIRED_SHA256)"
    artifact_url="$(kv_get "$stage/plan.env" ARTIFACT_URL)"
    rollback_target="$(kv_get "$stage/plan.env" ROLLBACK_TARGET_OPERATION_ID)"
    runtime_b64="$(kv_get "$stage/plan.env" RUNTIME_CONFIG_B64)"
    manage_b64="$(kv_get "$stage/plan.env" MANAGE_SCRIPT_B64)"

    if [ -n "$manage_b64" ]; then
        decode_b64_to_file "$manage_b64" "$stage/zero-node-manage.sh" 0755 || true
    fi

    if [ "$action" = "rollback" ]; then
        target_id="${rollback_target:-latest}"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "rolling back to backup $target_id" || true
        acquire_lock_file "$PUB_LOCK" 9 20 || {
            rm -rf "$stage"
            write_handoff_receipt "$op_id" "$kind" "rollback_failed" || true
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rollback_failed" "" "failed to acquire publication lock" || true
            return 1
        }
        if rollback_generation_unlocked "$target_id"; then
            release_lock_file "$PUB_LOCK" 9
            rm -rf "$stage"
            if ! write_handoff_receipt "$op_id" "$kind" "succeeded"; then
                warn "rollback to $target_id succeeded on host, but failed to persist receipt.json"
                report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "succeeded" "rolled back to backup $target_id" || true
                return 1
            fi
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "succeeded" "rolled back to backup $target_id" || true
            log "rollback to $target_id succeeded"
            return 0
        fi
        release_lock_file "$PUB_LOCK" 9
        rm -rf "$stage"
        write_handoff_receipt "$op_id" "$kind" "rollback_failed" || warn "failed to persist rollback_failed receipt.json"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rollback_failed" "" "failed to restore backup $target_id" || true
        return 1
    fi

    if [ -z "$artifact_url" ] || [ -z "$desired_sha" ] || [ -z "$runtime_b64" ]; then
        rm -rf "$stage"
        write_handoff_receipt "$op_id" "$kind" "failed" || true
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "maintenance plan missing artifact or runtime config" || true
        return 1
    fi

    if ! decode_b64_to_file "$runtime_b64" "$stage/runtime.json" 0600; then
        rm -rf "$stage"
        write_handoff_receipt "$op_id" "$kind" "failed" || true
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "invalid runtime config encoding" || true
        return 1
    fi

    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "downloading Zero $version" || true

    if ! http_get_to_file "$artifact_url" "$stage/zero" "Bearer $ZERO_PANEL_API_KEY" "$ZBOARD_SOURCE_ID"; then
        rm -rf "$stage"
        write_handoff_receipt "$op_id" "$kind" "failed" || true
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "failed to download Zero $version binary" || true
        return 1
    fi

    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "activating and verifying Zero $version" || true

    rc=0
    activate_staged_generation "$stage" "$op_id" "$desired_sha" "$panel_url" "$ZBOARD_SOURCE_ID" "$VERIFY_TIMEOUT" || rc=$?
    rm -rf "$stage"
    case "$rc" in
        0)
            if ! write_handoff_receipt "$op_id" "$kind" "succeeded"; then
                warn "operation $op_id activated Zero $version, but failed to persist succeeded receipt.json"
                report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "succeeded" "Zero $version activated and healthy" || true
                return 1
            fi
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "succeeded" "Zero $version activated and healthy" || true
            log "operation $op_id succeeded (Zero $version)"
            return 0
            ;;
        2)
            write_handoff_receipt "$op_id" "$kind" "rolled_back" || warn "failed to persist rolled_back receipt.json for operation $op_id"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rolled_back" "Zero $version failed health check; previous generation restored" "new binary failed health check" || true
            warn "operation $op_id rolled back cleanly"
            return 1
            ;;
        3)
            write_handoff_receipt "$op_id" "$kind" "rollback_failed" || warn "failed to persist rollback_failed receipt.json for operation $op_id"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rollback_failed" "" "Zero $version activation failed and automatic rollback failed" || true
            warn "operation $op_id rollback failed"
            return 1
            ;;
        *)
            write_handoff_receipt "$op_id" "$kind" "failed" || warn "failed to persist failed receipt.json for operation $op_id"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "preflight or config validation failed; current Zero unchanged" || true
            warn "operation $op_id failed before switching runtime"
            return 1
            ;;
    esac
}

cmd_maintain() {
    require_root
    ensure_handoff_v1_dir
    acquire_lock_file "$EXEC_LOCK" 8 60 || fail "failed to acquire executor lock $EXEC_LOCK"
    trap 'release_lock_file "$EXEC_LOCK" 8' EXIT
    cmd_maintain_unlocked "$@"
}

# Processes the frozen single-slot handoff file `/var/lib/zerodenet/maintenance/v1/request.json`
# and flushes any pending HTTPS reports. Never deletes request.json or receipt.json so Zero
# retains full cross-restart state visibility.
cmd_process_handoff() {
    require_root
    ensure_handoff_v1_dir
    acquire_lock_file "$EXEC_LOCK" 8 60 || fail "failed to acquire executor lock $EXEC_LOCK"
    trap 'release_lock_file "$EXEC_LOCK" 8' EXIT

    # First retry any previously undelivered terminal report.
    flush_pending_reports_unlocked || true

    if [ ! -r "$REQUEST_FILE" ]; then
        return 0
    fi
    reject_symlink_path "$REQUEST_FILE"

    cph_id=""
    cph_kind=""
    cph_rec_id=""
    cph_rec_state=""
    acquire_handoff_lock 10 || fail "failed to acquire handoff lock"
    cph_id="$(json_field "$REQUEST_FILE" operation_id)"
    cph_kind="$(json_field "$REQUEST_FILE" kind)"
    if [ -r "$RECEIPT_FILE" ]; then
        cph_rec_id="$(json_field "$RECEIPT_FILE" operation_id)"
        cph_rec_state="$(json_field "$RECEIPT_FILE" state)"
    fi
    release_handoff_lock

    if ! is_canonical_op_id "$cph_id"; then
        warn "ignoring invalid operation_id in $REQUEST_FILE"
        return 1
    fi
    # Fast idempotent no-op when this request already reached a terminal state.
    if [ "$cph_rec_id" = "$cph_id" ]; then
        case "$cph_rec_state" in
            succeeded|rolled_back|failed|rollback_failed)
                log "operation $cph_id already reached terminal state ($cph_rec_state); skipping duplicate execution"
                return 0
                ;;
        esac
    fi
    [ -n "$cph_kind" ] || cph_kind="kernel_update"
    cmd_maintain_unlocked "$cph_id" "$cph_kind"
}

cmd_status() {
    if [ -r "$RECEIPT_FILE" ]; then
        cat "$RECEIPT_FILE"
    elif [ -r "$REQUEST_FILE" ]; then
        cat "$REQUEST_FILE"
    elif [ -r "$EXEC_DIR/bootstrap-receipt.json" ]; then
        cat "$EXEC_DIR/bootstrap-receipt.json"
    else
        printf '{"state":"none"}\n'
    fi
}

usage() {
    cat <<'EOF'
Usage: zboard-zero-manage <command> [options]

Commands:
  install         [--panel-url URL --node-id ID [--bootstrap-token TOKEN]]
                  [--stage-dir DIR --operation-id ID --expected-sha SHA [--panel-url URL] [--source-id ID] [--enable-bbr]]
  process-handoff Process /var/lib/zerodenet/maintenance/v1/request.json and flush pending reports
  maintain        <operation_id> [kind]
  flush-reports   Retry delivering persisted pending HTTPS reports
  rollback        <operation_id|latest>
  repair-confirm  [operation_id] Verify live Zero health and clear local rollback_failed lock
  start           Start zero.service and verify health
  stop            Stop zero.service
  restart         Restart zero.service and verify health
  uninstall       --yes Remove Zero runtime, config, and maintenance state
  apply-bbr       Safely enable BBR+fq with backup, verification, and rollback on failure
  status          Print current maintenance handoff state
  version         Print manage script version and SHA-256
EOF
}

cmd="${1:-}"
[ -n "$cmd" ] || { usage >&2; exit 2; }
shift

case "$cmd" in
    install)         cmd_install "$@" ;;
    process-handoff) cmd_process_handoff "$@" ;;
    maintain)        cmd_maintain "$@" ;;
    flush-reports)   cmd_flush_reports "$@" ;;
    rollback)        cmd_rollback "$@" ;;
    repair-confirm)  cmd_repair_confirm "$@" ;;
    start)           cmd_start "$@" ;;
    stop)            cmd_stop "$@" ;;
    restart)         cmd_restart "$@" ;;
    uninstall)       cmd_uninstall "$@" ;;
    apply-bbr)       apply_bbr_sysctl ;;
    status)          cmd_status "$@" ;;
    version)         cmd_version "$@" ;;
    -h|--help|help)  usage ;;
    *) fail "unknown command: $cmd" ;;
esac
