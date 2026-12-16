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

ZBOARD_MANAGE_SCRIPT_VERSION="1.3.0"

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
    [ ! -d "$awf_dest" ] || return 1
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

http_get_to_file_status() {
    hgs_url="$1"
    hgs_out="$2"
    hgs_auth="${3:-}"
    hgs_src="${4:-}"
    if command -v curl >/dev/null 2>&1; then
        set -- -sSL --connect-timeout 15 --max-time 180 -w '%{http_code}'
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" -k
        [ -n "$hgs_auth" ] && set -- "$@" -H "Authorization: $hgs_auth"
        [ -n "$hgs_src" ] && set -- "$@" -H "X-Zero-Source-Id: $hgs_src"
        hgs_code="$(curl "$@" -o "$hgs_out" "$hgs_url" 2>/dev/null || printf '000')"
        printf '%s' "$hgs_code"
        case "$hgs_code" in
            2??) return 0 ;;
            *)   rm -f "$hgs_out"; return 1 ;;
        esac
    elif command -v wget >/dev/null 2>&1; then
        set -- -q -T 180
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" --no-check-certificate
        [ -n "$hgs_auth" ] && set -- "$@" --header="Authorization: $hgs_auth"
        [ -n "$hgs_src" ] && set -- "$@" --header="X-Zero-Source-Id: $hgs_src"
        if wget "$@" -O "$hgs_out" "$hgs_url"; then
            printf '200'
            return 0
        fi
        rm -f "$hgs_out"
        printf '000'
        return 1
    else
        fail "neither curl nor wget is available"
    fi
}

http_get_to_file() {
    http_get_to_file_status "$@" >/dev/null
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
    # Handoff values are canonical tokens; support newlines around the colon.
    case "$jf_file" in
        "$REQUEST_FILE"|"$RECEIPT_FILE")
            tr '\r\n' '  ' < "$jf_file" | sed -n "s/.*\"$jf_key\"[[:space:]]*:[[:space:]]*\"\\([^\"]*\\)\".*/\\1/p"
            return ;;
    esac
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
        *)
            # Enforce uint64 max (18446744073709551615)
            ico_len="${#1}"
            if [ "$ico_len" -gt 20 ]; then return 1; fi
            if [ "$ico_len" -eq 20 ]; then
                ico_ok="$(awk -v v="$1" 'BEGIN { print (("x" v) <= "x18446744073709551615") ? 1 : 0 }')"
                [ "$ico_ok" = "1" ] || return 1
            fi
            return 0
            ;;
    esac
}

# Exact unsigned decimal comparison up to uint64 max without 64-bit signed overflow.
# Prints -1 if a < b, 0 if a == b, 1 if a > b.
compare_uint64() {
    cu_a="$1"
    cu_b="$2"
    cu_la="${#cu_a}"
    cu_lb="${#cu_b}"
    if [ "$cu_la" -lt "$cu_lb" ]; then printf '%s' "-1"; return 0; fi
    if [ "$cu_la" -gt "$cu_lb" ]; then printf '%s' "1"; return 0; fi
    awk -v a="$cu_a" -v b="$cu_b" 'BEGIN { a="x" a; b="x" b; if (a < b) print -1; else if (a > b) print 1; else print 0 }'
}

is_valid_handoff_json_file() {
    ivh_path="$1"
    [ -r "$ivh_path" ] && [ ! -L "$ivh_path" ] && [ -f "$ivh_path" ] || return 1
    ivh_bytes="$(wc -c < "$ivh_path" 2>/dev/null | tr -d '[:space:]')"
    case "$ivh_bytes" in
        ''|*[!0-9]*) return 1 ;;
    esac
    [ "$ivh_bytes" -gt 0 ] && [ "$ivh_bytes" -le 4096 ] || return 1
    # v1 consists exclusively of two (request) or three (receipt) ASCII
    # string fields. Reject duplicate keys, unknown fields and trailing data.
    LC_ALL=C awk -v receipt="$([ "$ivh_path" = "$RECEIPT_FILE" ] && echo 1 || echo 0)" '
        { doc=doc $0 "\n" }
        END {
            if (doc !~ /^[ \t\r\n]*\{[^{}]*\}[ \t\r\n]*$/) exit 1
            sub(/^[ \t\r\n]*\{/, "", doc)
            sub(/\}[ \t\r\n]*$/, "", doc)
            n=split(doc, pairs, ",")
            if (n!=2+receipt) exit 1
            for (i=1;i<=n;i++) {
                if (pairs[i] !~ /^[ \t\r\n]*"[a-z_]+"[ \t\r\n]*:[ \t\r\n]*"[a-z0-9_]+"[ \t\r\n]*$/) exit 1
                split(pairs[i], parts, "\"")
                if (parts[2] in field) exit 1
                field[parts[2]]=parts[4]
            }
            if (field["operation_id"] !~ /^[1-9][0-9]*$/ || field["kind"]!="kernel_update") exit 1
            if (receipt && field["state"] !~ /^(running|succeeded|failed|rolled_back|rollback_failed)$/) exit 1
        }' "$ivh_path"
}

# Validates existing request.json and receipt.json against Zero's frozen v1 rules
# while caller holds handoff.lock.
# Return codes:
#   0 = valid and executable/writable for ($op_id, $kind)
#   2 = corrupt, ahead receipt (rec_id > op_id), mismatched request, or blocked earlier receipt (REFUSE!)
#   3 = already reached a terminal state for this exact op_id (idempotent skip)
validate_handoff_for_op_locked() {
    vho_op_id="$1"
    vho_kind="$2"
    VHO_REC_STATE=""

    if [ -e "$REQUEST_FILE" ] || [ -L "$REQUEST_FILE" ]; then
        if ! is_valid_handoff_json_file "$REQUEST_FILE"; then
            warn "corrupt or invalid request.json; refusing to mutate handoff state"
            return 2
        fi
        vho_req_id="$(json_field "$REQUEST_FILE" operation_id)"
        vho_req_kind="$(json_field "$REQUEST_FILE" kind)"
        if ! is_canonical_op_id "$vho_req_id" || [ "$vho_req_kind" != "kernel_update" ]; then
            warn "request.json has invalid operation_id ($vho_req_id) or kind ($vho_req_kind); refusing"
            return 2
        fi
        if [ "$vho_req_id" != "$vho_op_id" ] || [ "$vho_req_kind" != "$vho_kind" ]; then
            warn "request.json ($vho_req_id/$vho_req_kind) does not match operation ($vho_op_id/$vho_kind); refusing"
            return 2
        fi
    fi

    if [ -e "$RECEIPT_FILE" ] || [ -L "$RECEIPT_FILE" ]; then
        if ! is_valid_handoff_json_file "$RECEIPT_FILE"; then
            warn "corrupt or invalid receipt.json; preserving evidence and refusing execution"
            return 2
        fi
        vho_rec_id="$(json_field "$RECEIPT_FILE" operation_id)"
        vho_rec_kind="$(json_field "$RECEIPT_FILE" kind)"
        vho_rec_state="$(json_field "$RECEIPT_FILE" state)"
        if ! is_canonical_op_id "$vho_rec_id" || [ "$vho_rec_kind" != "kernel_update" ]; then
            warn "receipt.json has corrupt operation_id ($vho_rec_id) or kind ($vho_rec_kind); preserving evidence and refusing"
            return 2
        fi
        case "$vho_rec_state" in
            running|succeeded|rolled_back|failed|rollback_failed) ;;
            *)
                warn "receipt.json has invalid executor state '$vho_rec_state'; preserving evidence and refusing"
                return 2
                ;;
        esac
        vho_cmp="$(compare_uint64 "$vho_rec_id" "$vho_op_id")"
        if [ "$vho_cmp" = "1" ]; then
            warn "receipt.json operation_id ($vho_rec_id) is ahead of request ($vho_op_id); preserving evidence and refusing"
            return 2
        fi
        if [ "$vho_cmp" = "0" ]; then
            VHO_REC_STATE="$vho_rec_state"
            case "$vho_rec_state" in
                succeeded|rolled_back|failed|rollback_failed)
                    return 3
                    ;;
                running)
                    return 0
                    ;;
            esac
        fi
        if [ "$vho_cmp" = "-1" ]; then
            case "$vho_rec_state" in
                succeeded|rolled_back|failed)
                    return 0
                    ;;
                *)
                    warn "earlier receipt.json operation $vho_rec_id is in non-replaceable state '$vho_rec_state'; refusing operation $vho_op_id"
                    return 2
                    ;;
            esac
        fi
    fi
    return 0
}

# Frozen contract: executor writes ONLY receipt.json inside /var/lib/zerodenet/maintenance/v1
# under handoff.lock, NEVER writes `accepted`, and NEVER overwrites corrupt/ahead receipts,
# newer requests, or already-terminal receipts for the same operation_id.
write_handoff_receipt() {
    whr_op_id="$1"
    whr_kind="$2"
    whr_state="$3"
    whr_mode="${4:-${EXECUTION_MODE:-local}}"
    case "$whr_state" in
        running|succeeded|rolled_back|failed|rollback_failed) ;;
        *) warn "refusing invalid executor receipt state: $whr_state"; return 1 ;;
    esac
    ensure_handoff_v1_dir
    acquire_handoff_lock 10 || return 1

    if [ ! -e "$REQUEST_FILE" ] && [ ! -L "$REQUEST_FILE" ]; then
        if [ "$whr_mode" = reverse ] || [ "$whr_mode" = replay ]; then
            release_handoff_lock
            warn "request.json disappeared; refusing to commit maintenance as bootstrap"
            return 1
        fi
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

    if [ "$whr_mode" = replay ] && is_valid_handoff_json_file "$RECEIPT_FILE" &&
       [ "$(json_field "$RECEIPT_FILE" operation_id)" = "$whr_op_id" ] &&
       [ "$(json_field "$RECEIPT_FILE" state)" = "$whr_state" ]; then
        # A subsequent request may already exist. Never overwrite it.
        release_handoff_lock
        return 0
    fi
    whr_vrc=0
    validate_handoff_for_op_locked "$whr_op_id" "$whr_kind" || whr_vrc=$?
    if [ "$whr_vrc" = "2" ]; then
        release_handoff_lock
        return 1
    fi
    if [ "$whr_vrc" = "3" ]; then
        release_handoff_lock
        if [ "$VHO_REC_STATE" = "$whr_state" ]; then
            return 0
        fi
        warn "refusing to overwrite terminal receipt ($VHO_REC_STATE -> $whr_state) for operation $whr_op_id"
        return 1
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
            if [ -e "$REQUEST_FILE" ] || [ -e "$RECEIPT_FILE" ]; then
                if ! is_valid_handoff_json_file "$REQUEST_FILE" || ! is_valid_handoff_json_file "$RECEIPT_FILE"; then
                    release_handoff_lock
                    warn "refusing to rebind an incomplete or corrupt handoff"
                    return 1
                fi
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
        printf 'symlink\n' > "$bcc_backup/old_config_kind" || return 1
        readlink "$CURRENT_LINK" > "$bcc_backup/old_link" || return 1
    elif [ -f "$CURRENT_LINK" ]; then
        printf 'file\n' > "$bcc_backup/old_config_kind" || return 1
        cp -a "$CURRENT_LINK" "$bcc_backup/current.json" || return 1
        printf '\n' > "$bcc_backup/old_link" || return 1
    else
        printf 'missing\n' > "$bcc_backup/old_config_kind" || return 1
        printf '\n' > "$bcc_backup/old_link" || return 1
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
            cp -a "$rcc_backup/current.json" "$CURRENT_LINK.rollback" || return 1
            mv -f "$CURRENT_LINK.rollback" "$CURRENT_LINK" || return 1
            ;;
        missing)
            rm -f "$CURRENT_LINK"
            ;;
        *)
            return 1
            ;;
    esac
}

# Read only the top-level identity of a Zero health response. Skip nested
# extensions as complete values. No jq/Python requirement on minimal hosts.
health_identity() {
    "$1" health --json --socket "$CONTROL_SOCKET" 2>/dev/null > "$2" || return 1
    LC_ALL=C awk '
    function ws() { sub(/^[ \t\r\n]+/, "", doc) }
    function take(c) {
        ws()
        if (substr(doc,1,1) != c) return 0
        doc=substr(doc,2)
        return 1
    }
    function quoted(    token) {
        ws()
        if (!match(doc,/^"([^"\\[:cntrl:]]|\\(["\\\/bfnrt]|u[0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F]))*"/)) exit 1
        token=substr(doc,1,RLENGTH)
        doc=substr(doc,RLENGTH+1)
        return token
    }
    function value(depth,    k,token) {
        if (depth>32) exit 1
        if (take("{")) {
            if (!take("}")) {
                do {
                    k=quoted()
                    if (!take(":")) exit 1
                    token=value(depth+1)
                    if (depth==0) {
                        k=substr(k,2,length(k)-2)
                        if (k in fields || k ~ /\\/) exit 1
                        fields[k]=token
                    }
                } while (take(","))
                if (!take("}")) exit 1
            }
        } else if (take("[")) {
            if (!take("]")) {
                do { value(depth+1) } while (take(","))
                if (!take("]")) exit 1
            }
        } else if (substr(doc,1,1)=="\"") return quoted()
        else {
            if (!match(doc,/^(true|false|null|-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?)/)) exit 1
            token=substr(doc,1,RLENGTH)
            doc=substr(doc,RLENGTH+1)
            return token
        }
        return ""
    }
    { doc=doc $0 "\n"; if(length(doc)>1048576) {oversize=1;exit 1} }
    END {
        if (oversize) exit 1
        value(0); ws()
        id=fields["core_instance_id"]; ver=fields["engine_build_id"]; sha=fields["binary_sha256"]
        if (doc!="" || fields["healthy"]!="true" || id !~ /^"[A-Za-z0-9_.:-]+"$/ ||
            ver !~ /^"[A-Za-z0-9_.+-]+"$/ || length(sha)!=66 || sha !~ /^"[0-9a-f]+"$/) exit 1
        print substr(id,2,length(id)-2),substr(ver,2,length(ver)-2),substr(sha,2,64)
    }' "$2"
}

live_identity() (
    snapshot=$(mktemp) || exit 1
    trap 'rm -f "$snapshot"' EXIT
    health_identity "$1" "$snapshot"
)

verify_zero_healthy() {
    vzh_sha="${1:-}"
    vzh_timeout="${2:-$VERIFY_TIMEOUT}"
    vzh_cfg_sha="${3:-}"
    vzh_ver="${4:-}"
    [ -x "$BIN_PATH" ] || return 1
    vzh_previous="${5:-}"
    vzh_cur_sha="$(sha256sum "$BIN_PATH" 2>/dev/null | awk '{print $1}')"
    [ -n "$vzh_cur_sha" ] && { [ -z "$vzh_sha" ] || [ "$vzh_cur_sha" = "$vzh_sha" ]; } || return 1
    if [ -n "$vzh_cfg_sha" ]; then
        [ -r "$CURRENT_LINK" ] || return 1
        vzh_cur_cfg_sha="$(sha256sum "$CURRENT_LINK" 2>/dev/null | awk '{print $1}')"
        [ "$vzh_cur_cfg_sha" = "$vzh_cfg_sha" ] || return 1
    fi
    vzh_cur_ver="$(detect_installed_version)"
    [ -n "$vzh_cur_ver" ] && { [ -z "$vzh_ver" ] || [ "$vzh_cur_ver" = "${vzh_ver#v}" ]; } || return 1
    if [ -r "$CURRENT_LINK" ] && ! "$BIN_PATH" validate "$CURRENT_LINK" >/dev/null 2>&1; then
        return 1
    fi
    vzh_elapsed=0
    while [ "$vzh_elapsed" -lt "$vzh_timeout" ]; do
        if "$SYSTEMCTL" is-active --quiet zero >/dev/null 2>&1; then
            if vzh_out="$(live_identity "$BIN_PATH")"; then
                # Identity fields are restricted to unambiguous ASCII tokens.
                set -- $vzh_out
                if [ "$#" = 3 ] && [ "$1" != "$vzh_previous" ] && [ "${2#v}" = "$vzh_cur_ver" ] && [ "$3" = "$vzh_cur_sha" ]; then
                    return 0
                fi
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

write_stage_record() {
    wsr_file="$1"
    wsr_stage="$2"
    wsr_action="${3:-upgrade}"
    wsr_target_sha="${4:-}"
    wsr_target_ver="${5:-}"
    wsr_target_cfg_sha="${6:-}"
    wsr_rb_target="${7:-}"
    wsr_panel_url="${8:-}"
    wsr_source_id="${9:-}"
    atomic_write_file "$wsr_file" 0600 "$(printf 'STAGE=%s\nACTION=%s\nTARGET_SHA=%s\nTARGET_VERSION=%s\nTARGET_CONFIG_SHA=%s\nROLLBACK_TARGET=%s\nPANEL_URL=%s\nSOURCE_ID=%s\n' \
        "$wsr_stage" \
        "$wsr_action" \
        "$wsr_target_sha" \
        "$wsr_target_ver" \
        "$wsr_target_cfg_sha" \
        "$wsr_rb_target" \
        "$wsr_panel_url" \
        "$wsr_source_id")"
}

# Core atomic staged installer/upgrader shared by bootstrap install, SSH install,
# and frozen maintenance.notify.v1 reverse upgrades.
# Leaves durable terminal stage marker (`activated`/`rolled_back`/`rollback_failed`)
# in `$EXEC_DIR/stage-$op_id.env`; callers remove it ONLY AFTER terminal receipt.json
# is durably persisted.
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

    if ! "$act_stage/zero" --help 2>&1 | grep -q "zero health"; then
        warn "candidate lacks the local health probe; deployment unchanged"
        return 1
    fi
    if ! "$act_stage/zero" build_info >/dev/null; then
        warn "staged zero binary failed build_info preflight"
        return 1
    fi
    if ! "$act_stage/zero" validate "$act_stage/runtime.json" >/dev/null; then
        printf 'ZBOARD_CONFIG_VALIDATION_REJECTED_CURRENT_UNCHANGED\n' >&2
        return 1
    fi
    act_target_ver="$("$act_stage/zero" build_info 2>/dev/null | awk -F': ' '$1=="build_id"{print $2; exit}' | sed 's/^v//' || true)"
    act_target_cfg_sha="$(sha256sum "$act_stage/runtime.json" 2>/dev/null | awk '{print $1}' || true)"

    [ -n "$act_target_ver" ] && [ -n "$act_target_cfg_sha" ] || return 1
    install -d -m 0755 "$ROOT/usr/local/bin" "$GEN_DIR" "$BACKUP_ROOT" "$ROOT/usr/local/sbin" || return 1
    ensure_handoff_v1_dir
    acquire_lock_file "$PUB_LOCK" 9 20 || {
        warn "failed to acquire publication lock $PUB_LOCK"
        return 1
    }

    # Crash-recovery guard inside publication lock:
    if [ -r "$act_stage_rec" ]; then
        act_prev_stage="$(kv_get "$act_stage_rec" STAGE)"
        act_prev_sha="$(kv_get "$act_stage_rec" TARGET_SHA)"
        if [ "$act_prev_stage" = "activated" ] && [ "$act_prev_sha" = "$act_expected_sha" ]; then
            log "operation $act_op_id already activated; skipping duplicate swap and restart"
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ACTIVATED=1\n'
            return 0
        fi
        if [ "$act_prev_stage" = "rolled_back" ]; then
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
            return 2
        fi
        if [ "$act_prev_stage" = "rollback_failed" ]; then
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
            return 3
        fi
        if [ "$act_prev_stage" = "rolling_back" ] || [ "$act_prev_stage" = "switching" ]; then
            log "resuming interrupted rollback for operation $act_op_id"
            if rollback_generation_unlocked "$act_op_id"; then
                write_stage_record "$act_stage_rec" "rolled_back" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id" || true
                release_lock_file "$PUB_LOCK" 9
                printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
                return 2
            fi
            write_stage_record "$act_stage_rec" "rollback_failed" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id" || true
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
            return 3
        fi
        if [ "$act_prev_stage" = "switched" ] && [ "$act_prev_sha" = "$act_expected_sha" ]; then
            log "resuming post-switch verification for operation $act_op_id without repeating binary swap"
            if verify_zero_healthy "$act_expected_sha" "$act_verify_timeout" "$act_target_cfg_sha" "$act_target_ver" "$(cat "$act_backup/old_instance" 2>/dev/null || true)"; then
                if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
                    write_handoff_binding "$act_panel_url" "$act_source_id" || true
                fi
                write_stage_record "$act_stage_rec" "activated" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "" "$act_panel_url" "$act_source_id" || true
                printf '%s\n' "$act_op_id" > "$BACKUP_ROOT/latest"
                release_lock_file "$PUB_LOCK" 9
                printf 'ZBOARD_KERNEL_ACTIVATED=1\n'
                return 0
            fi
            warn "resumed operation $act_op_id is unhealthy; attempting automatic rollback"
            write_stage_record "$act_stage_rec" "rolling_back" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id" || true
            if rollback_generation_unlocked "$act_op_id"; then
                write_stage_record "$act_stage_rec" "rolled_back" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id" || true
                release_lock_file "$PUB_LOCK" 9
                printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
                return 2
            fi
            write_stage_record "$act_stage_rec" "rollback_failed" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id" || true
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
            return 3
        fi
    fi

    # Never overwrite an already-created pre-switch backup for the same operation_id.
    if [ ! -f "$act_backup/had_bin" ]; then
        install -d -m 0700 "$act_backup" || { release_lock_file "$PUB_LOCK" 9; return 1; }
        act_had_bin=0; act_had_env=0; act_had_service=0; act_had_manage=0; act_old_active=0; act_old_enabled=0
        backup_current_configuration "$act_backup" || { release_lock_file "$PUB_LOCK" 9; return 1; }
        if [ -f "$BIN_PATH" ]; then
            cp -a "$BIN_PATH" "$act_backup/zero" || { release_lock_file "$PUB_LOCK" 9; return 1; }
            act_had_bin=1
            sha256sum "$BIN_PATH" 2>/dev/null | awk '{print $1}' > "$act_backup/old_binary_sha256" || true
            detect_installed_version > "$act_backup/old_version" || true
        fi
        if [ -r "$CURRENT_LINK" ]; then
            sha256sum "$CURRENT_LINK" 2>/dev/null | awk '{print $1}' > "$act_backup/old_config_sha256" || true
        fi
        if [ -f "$ZERO_ENV" ]; then cp -a "$ZERO_ENV" "$act_backup/zero.env" || { release_lock_file "$PUB_LOCK" 9; return 1; }; act_had_env=1; fi
        if [ -f "$ZERO_UNIT" ]; then cp -a "$ZERO_UNIT" "$act_backup/zero.service" || { release_lock_file "$PUB_LOCK" 9; return 1; }; act_had_service=1; fi
        if [ -f "$MANAGE_PATH" ]; then cp -a "$MANAGE_PATH" "$act_backup/zboard-zero-manage" || { release_lock_file "$PUB_LOCK" 9; return 1; }; act_had_manage=1; fi
        if "$SYSTEMCTL" is-active --quiet zero >/dev/null 2>&1; then act_old_active=1; fi
        if "$SYSTEMCTL" is-enabled --quiet zero >/dev/null 2>&1; then act_old_enabled=1; fi
        printf '%s\n' "$act_had_env" > "$act_backup/had_env" || { release_lock_file "$PUB_LOCK" 9; return 1; }
        printf '%s\n' "$act_had_service" > "$act_backup/had_service" || { release_lock_file "$PUB_LOCK" 9; return 1; }
        printf '%s\n' "$act_had_manage" > "$act_backup/had_manage" || { release_lock_file "$PUB_LOCK" 9; return 1; }
        printf '%s\n' "$act_old_active" > "$act_backup/old_active" || { release_lock_file "$PUB_LOCK" 9; return 1; }
        printf '%s\n' "$act_old_enabled" > "$act_backup/old_enabled" || { release_lock_file "$PUB_LOCK" 9; return 1; }
        printf '%s\n' "$act_had_bin" > "$act_backup/had_bin" || { release_lock_file "$PUB_LOCK" 9; return 1; }
    fi

    # The old CLI may predate health. The candidate can also query the old
    # daemon via the same local IPC contract. Never substitute a disk ID.
    act_live=""
    if [ -x "$BIN_PATH" ]; then
        act_live="$(live_identity "$BIN_PATH" || live_identity "$act_stage/zero" || true)"
    fi
    act_old_id="${act_live%% *}"
    if [ "${ZERO_SKIP_PLATFORM_CHECK:-0}" != 1 ] && ! sync -f "$act_backup"; then
        release_lock_file "$PUB_LOCK" 9
        return 1
    fi
    if ! atomic_write_file "$act_backup/old_instance" 0600 "$act_old_id" ||
       ! write_stage_record "$act_stage_rec" "switching" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id"; then
        release_lock_file "$PUB_LOCK" 9
        return 1
    fi

    # Event-state ownership isolation (preserve on same panel+source, isolate on foreign owner).
    if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
        act_owner_hash="$(printf '["%s/api/zero/events","%s"]' "${act_panel_url%/}" "$act_source_id" | sha256sum | awk '{print $1}')"
        if [ -f "$EVENT_OWNER_FILE" ] && [ "$(cat "$EVENT_OWNER_FILE")" != "$act_owner_hash" ]; then
            cp -p "$EVENT_OWNER_FILE" "$act_backup/event-state.owner" || { release_lock_file "$PUB_LOCK" 9; return 4; }
            if [ -f "$EVENT_OUTBOX" ]; then
                if [ -x "$act_stage/cleanup-zero-node.sh" ]; then
                    sh "$act_stage/cleanup-zero-node.sh" stop --yes >/dev/null 2>&1 || "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
                else
                    "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
                fi
                mv "$EVENT_OUTBOX" "$act_backup/event-state.outbox" || { release_lock_file "$PUB_LOCK" 9; return 4; }
            fi
        fi
        atomic_write_file "$EVENT_OWNER_FILE" 0600 "$(printf '%s\n' "$act_owner_hash")" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    fi

    install -m 0755 "$act_stage/zero" "$BIN_PATH.next" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    mv -f "$BIN_PATH.next" "$BIN_PATH" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    install -m 0600 "$act_stage/runtime.json" "$act_generation" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    if [ -f "$act_stage/zero.env" ]; then
        install -m 0600 "$act_stage/zero.env" "$ZERO_ENV" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    fi
    write_systemd_units "$BIN_PATH" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
        write_panel_env "$act_panel_url" "$act_source_id" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    fi
    if [ -f "$act_stage/cleanup-zero-node.sh" ]; then
        install -m 0755 "$act_stage/cleanup-zero-node.sh" "$CLEANUP_PATH" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    fi
    if [ -f "$act_stage/zero-node-manage.sh" ]; then
        if validate_manage_script "$act_stage/zero-node-manage.sh"; then
            install -m 0755 "$act_stage/zero-node-manage.sh" "$MANAGE_PATH.tmp.$$" || { release_lock_file "$PUB_LOCK" 9; return 4; }
            if command -v sync >/dev/null 2>&1; then
                sync "$MANAGE_PATH.tmp.$$" 2>/dev/null || true
            fi
            mv -f "$MANAGE_PATH.tmp.$$" "$MANAGE_PATH" || { release_lock_file "$PUB_LOCK" 9; return 4; }
        else
            warn "staged zero-node-manage.sh failed syntax validation; preserving existing $MANAGE_PATH"
        fi
    fi

    atomic_symlink_replace "$act_generation" "$CURRENT_LINK" || { release_lock_file "$PUB_LOCK" 9; return 4; }
    write_stage_record "$act_stage_rec" "switched" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "" "$act_panel_url" "$act_source_id" || { release_lock_file "$PUB_LOCK" 9; return 4; }

    "$SYSTEMCTL" daemon-reload || { release_lock_file "$PUB_LOCK" 9; return 4; }
    "$SYSTEMCTL" enable zero >/dev/null 2>&1 || true
    "$SYSTEMCTL" enable --now zboard-zero-maintenance.path >/dev/null 2>&1 || "$SYSTEMCTL" enable zboard-zero-maintenance.path >/dev/null 2>&1 || true
    "$SYSTEMCTL" enable zboard-zero-maintenance.service >/dev/null 2>&1 || true
    "$SYSTEMCTL" enable --now zboard-zero-maintenance.timer >/dev/null 2>&1 || "$SYSTEMCTL" enable zboard-zero-maintenance.timer >/dev/null 2>&1 || true

    if ! "$SYSTEMCTL" restart zero || ! verify_zero_healthy "$act_expected_sha" "$act_verify_timeout" "$act_target_cfg_sha" "$act_target_ver" "$act_old_id"; then
        warn "new Zero generation failed health verification; attempting automatic rollback"
        write_stage_record "$act_stage_rec" "rolling_back" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id" || true
        if rollback_generation_unlocked "$act_op_id"; then
            write_stage_record "$act_stage_rec" "rolled_back" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id" || true
            release_lock_file "$PUB_LOCK" 9
            printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
            return 2
        fi
        write_stage_record "$act_stage_rec" "rollback_failed" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "$act_op_id" "$act_panel_url" "$act_source_id" || true
        release_lock_file "$PUB_LOCK" 9
        printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
        return 3
    fi

    # Frozen contract: write binding.json LAST after deployment succeeds!
    if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
        write_handoff_binding "$act_panel_url" "$act_source_id" || warn "failed to update maintenance binding.json"
    fi
    write_stage_record "$act_stage_rec" "activated" "upgrade" "$act_expected_sha" "$act_target_ver" "$act_target_cfg_sha" "" "$act_panel_url" "$act_source_id" || true
    printf '%s\n' "$act_op_id" > "$BACKUP_ROOT/latest"
    release_lock_file "$PUB_LOCK" 9
    printf 'ZBOARD_KERNEL_ACTIVATED=1\n'
    return 0
}

rollback_generation_unlocked() {
    rb_op_id="$1"
    rb_want_sha="${2:-}"
    rb_want_cfg_sha="${3:-}"
    rb_want_ver="${4:-}"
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

    # Pre-verify backup metadata against panel-locked rollback target if provided.
    if [ -z "$rb_want_sha" ] && [ -r "$rb_backup/old_binary_sha256" ]; then
        rb_want_sha="$(tr -d '[:space:]' < "$rb_backup/old_binary_sha256")"
    fi
    if [ -z "$rb_want_cfg_sha" ] && [ -r "$rb_backup/old_config_sha256" ]; then
        rb_want_cfg_sha="$(tr -d '[:space:]' < "$rb_backup/old_config_sha256")"
    fi
    if [ -z "$rb_want_ver" ] && [ -r "$rb_backup/old_version" ]; then
        rb_want_ver="$(tr -d '[:space:]' < "$rb_backup/old_version")"
    fi

    if [ "$rb_had_bin" = "1" ]; then
        install -m 0755 "$rb_backup/zero" "$BIN_PATH.rollback" || return 1
        mv -f "$BIN_PATH.rollback" "$BIN_PATH" || return 1
    else
        rm -f "$BIN_PATH"
    fi
    restore_current_configuration "$rb_backup" || return 1
    if [ "$rb_had_env" = "1" ]; then
        cp -a "$rb_backup/zero.env" "$ZERO_ENV" || return 1
    else
        rm -f "$ZERO_ENV"
    fi
    if [ "$rb_had_service" = "1" ]; then
        cp -a "$rb_backup/zero.service" "$ZERO_UNIT" || return 1
    else
        rm -f "$ZERO_UNIT"
    fi
    if [ -f "$rb_backup/had_manage" ] && [ "$(cat "$rb_backup/had_manage")" = "1" ] && [ -f "$rb_backup/zboard-zero-manage" ]; then
        if validate_manage_script "$rb_backup/zboard-zero-manage"; then
            install -m 0755 "$rb_backup/zboard-zero-manage" "$MANAGE_PATH.rollback" || return 1
            mv -f "$MANAGE_PATH.rollback" "$MANAGE_PATH" || return 1
        fi
    fi
    if [ -f "$rb_backup/event-state.outbox" ]; then
        "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
        mv "$rb_backup/event-state.outbox" "$EVENT_OUTBOX" || return 1
    fi
    if [ -f "$rb_backup/event-state.owner" ]; then
        cp -p "$rb_backup/event-state.owner" "$EVENT_OWNER_FILE" || return 1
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
        verify_zero_healthy "$rb_want_sha" "$VERIFY_TIMEOUT" "$rb_want_cfg_sha" "$rb_want_ver" || return 1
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
# Strictly requires BOTH valid request.json and receipt.json currently locked
# in `rollback_failed`, plus live verified Zero health, installed version, and
# valid config before transitioning `rollback_failed` -> `rolled_back` under
# short `handoff.lock` and appending an immutable local repair audit record.
clear_rollback_failed_receipt_if_healthy() {
    crf_expected_op="${1:-}"
    crf_reason="${2:-manual_repair_confirm}"
    verify_zero_healthy "" 5 || {
        warn "Zero is not currently active and passing JSON health/config checks; refusing to clear rollback_failed lock"
        return 1
    }
    crf_ver="$(detect_installed_version)"
    crf_bin_sha="$(sha256sum "$BIN_PATH" 2>/dev/null | awk '{print $1}' || true)"
    crf_cfg_sha=""
    if [ -r "$CURRENT_LINK" ]; then
        crf_cfg_sha="$(sha256sum "$CURRENT_LINK" 2>/dev/null | awk '{print $1}' || true)"
    fi
    if [ -z "$crf_ver" ] || [ -z "$crf_bin_sha" ] || [ -z "$crf_cfg_sha" ]; then
        warn "unable to verify installed Zero version/binary/config identity; refusing to clear rollback_failed lock"
        return 1
    fi

    ensure_handoff_v1_dir
    acquire_handoff_lock 10 || return 1
    if ! is_valid_handoff_json_file "$REQUEST_FILE" || ! is_valid_handoff_json_file "$RECEIPT_FILE"; then
        release_handoff_lock
        warn "missing or corrupt request.json / receipt.json; cannot confirm rollback_failed repair on unknown state"
        return 1
    fi
    crf_req_id="$(json_field "$REQUEST_FILE" operation_id)"
    crf_req_kind="$(json_field "$REQUEST_FILE" kind)"
    crf_rec_id="$(json_field "$RECEIPT_FILE" operation_id)"
    crf_rec_kind="$(json_field "$RECEIPT_FILE" kind)"
    crf_rec_state="$(json_field "$RECEIPT_FILE" state)"
    if ! is_canonical_op_id "$crf_req_id" || ! is_canonical_op_id "$crf_rec_id" || [ "$crf_req_kind" != "kernel_update" ] || [ "$crf_rec_kind" != "kernel_update" ]; then
        release_handoff_lock
        warn "invalid request.json or receipt.json metadata; refusing unlock"
        return 1
    fi
    if [ -n "$crf_expected_op" ] && [ "$crf_rec_id" != "$crf_expected_op" ]; then
        release_handoff_lock
        warn "receipt.json operation_id ($crf_rec_id) does not match requested operation ($crf_expected_op)"
        return 1
    fi
    if [ "$crf_req_id" != "$crf_rec_id" ]; then
        release_handoff_lock
        warn "request.json ($crf_req_id) and receipt.json ($crf_rec_id) mismatch; refusing unlock"
        return 1
    fi
    if [ "$crf_rec_state" != "rollback_failed" ]; then
        release_handoff_lock
        warn "maintenance receipt is in state '$crf_rec_state' (expected 'rollback_failed'); refusing repair-confirm"
        return 1
    fi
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
    printf '%s operation_id=%s prev=rollback_failed next=rolled_back reason=%s version=%s binary_sha256=%s config_sha256=%s\n' \
        "$(date -u '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || printf unknown)" \
        "$crf_rec_id" "$crf_reason" "$crf_ver" "$crf_bin_sha" "$crf_cfg_sha" >> "$EXEC_DIR/repair-audit.log" 2>/dev/null || true
    log "cleared local rollback_failed lock for operation $crf_rec_id -> rolled_back (Zero $crf_ver verified healthy)"
    return 0
}

cmd_repair_confirm() {
    require_root
    ensure_handoff_v1_dir
    acquire_lock_file "$EXEC_LOCK" 8 60 || fail "failed to acquire executor lock"
    trap 'release_lock_file "$EXEC_LOCK" 8' EXIT
    flush_pending_reports_unlocked || fail "deliver pending report before confirming repair"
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
    [ ! -e "$PENDING_REPORT_FILE" ] || return 1
    ppr_content=$(printf 'OP_ID=%s\nSTATUS=%s\nMESSAGE=%s\nERROR=%s\nPLATFORM_OS=%s\nARCHITECTURE=%s\nLIBC=%s\nINSTALLED_VERSION=%s\nINSTALLED_SHA256=%s\nAPPLIED_CONFIG_SHA256=%s\nRECEIPT_KIND=%s\nREPORT_PANEL=%s\nREPORT_SOURCE=%s\nEXECUTION_MODE=%s\n' \
        "$ppr_op_id" \
        "$ppr_status" \
        "$(printf '%s' "$ppr_msg" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ppr_err" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ppr_os" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ppr_arch" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ppr_libc" | tr '\n\r' '  ')" \
        "$ppr_ver" \
        "$ppr_sha" \
        "$ppr_cfg_sha" "$2" "$3" "$4" "${EXECUTION_MODE:-local}")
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
            atomic_write_file "$drp_archive" 0600 "$(printf 'HTTP_STATUS=%s\nRESPONSE=%s\n%s\n' "$drp_code" "$drp_resp" "$drp_body")" || return 1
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

    ros_kind="${8:-}"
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
            persist_pending_report "$ros_op_id" "$ros_status" "$ros_message" "$ros_err" "$ros_os" "$ros_arch" "$ros_libc" "$ros_ver" "$ros_sha" "$ros_cfg_sha" "$ros_kind" "$ros_panel_url" "$ros_source_id" || return 1
            return 0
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
        return 0
    fi
    return 1
}

flush_pending_reports_unlocked() {
    [ -e "$PENDING_REPORT_FILE" ] || return 0
    [ -f "$PENDING_REPORT_FILE" ] && [ -r "$PENDING_REPORT_FILE" ] && [ ! -L "$PENDING_REPORT_FILE" ] || return 1
    if [ "$#" = 3 ]; then
        fpr_panel="$1"; fpr_source="$2"; fpr_key="$3"
    else
        [ -r "$PANEL_ENV" ] && [ -r "$ZERO_ENV" ] || return 1
        read_panel_env
        read_connector_key
        fpr_panel="$ZBOARD_PANEL_URL"; fpr_source="$ZBOARD_SOURCE_ID"; fpr_key="$ZERO_PANEL_API_KEY"
    fi
    fpr_op_id="$(kv_get "$PENDING_REPORT_FILE" OP_ID)"
    fpr_status="$(kv_get "$PENDING_REPORT_FILE" STATUS)"
    is_canonical_op_id "$fpr_op_id" || return 1
    case "$fpr_status" in succeeded|rolled_back|failed|rollback_failed) ;; *) return 1 ;; esac
    fpr_kind="$(kv_get "$PENDING_REPORT_FILE" RECEIPT_KIND)"
    if [ -n "$fpr_kind" ]; then
        [ "$fpr_kind" = kernel_update ] &&
            [ "$fpr_panel" = "$(kv_get "$PENDING_REPORT_FILE" REPORT_PANEL)" ] &&
            [ "$fpr_source" = "$(kv_get "$PENDING_REPORT_FILE" REPORT_SOURCE)" ] || return 1
        fpr_mode="$(kv_get "$PENDING_REPORT_FILE" EXECUTION_MODE)"
        if [ "$fpr_mode" = reverse ]; then fpr_mode=replay; fi
        write_handoff_receipt "$fpr_op_id" "$fpr_kind" "$fpr_status" "$fpr_mode" || return 1
        rm -f "$EXEC_DIR/stage-$fpr_op_id.env"
    fi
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
    deliver_report_payload "$fpr_panel" "$fpr_source" "$fpr_key" "$fpr_op_id" "$fpr_body" || fpr_rc=$?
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

    ensure_handoff_v1_dir
    acquire_lock_file "$EXEC_LOCK" 8 60 || fail "failed to acquire executor lock"
    trap 'release_lock_file "$EXEC_LOCK" 8' EXIT
    flush_pending_reports_unlocked || fail "pending maintenance report still requires delivery"

    # Mode A: Pre-staged local/SSH installation (unified with KernelInstaller).
    if [ -n "$stage_dir" ]; then
        [ -n "$operation_id" ] || fail "--operation-id is required with --stage-dir"
        [ -n "$expected_sha" ] || fail "--expected-sha is required with --stage-dir"
        install_self_script "$self_script"
        if [ -r "$stage_dir/panel.env" ]; then
            [ -n "$panel_url" ] || panel_url="$(kv_get "$stage_dir/panel.env" ZBOARD_PANEL_URL)"
            [ -n "$source_id" ] || source_id="$(kv_get "$stage_dir/panel.env" ZBOARD_SOURCE_ID)"
        fi
        act_rc=0
        activate_staged_generation "$stage_dir" "$operation_id" "$expected_sha" "$panel_url" "$source_id" "$VERIFY_TIMEOUT" || act_rc=$?
        [ "$act_rc" != 4 ] || return 4
        rm -f "$EXEC_DIR/stage-$operation_id.env"
        if [ "$act_rc" != "0" ]; then
            return "$act_rc"
        fi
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
    trap 'rm -rf "$stage"; release_lock_file "$EXEC_LOCK" 8' EXIT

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

    write_handoff_receipt "$op_id" "kernel_update" "running" || fail "cannot record bootstrap operation"
    report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "running" "downloading Zero $version" || true

    log "downloading Zero $version ($artifact_sha)..."
    if ! http_get_to_file "$artifact_url" "$stage/zero" "Bearer $connector_key" "$source_id"; then
        finalize_maintenance_terminal_state "$op_id" "kernel_update" "failed" "" "$panel_url" "$source_id" "$connector_key" "" "failed to download Zero artifact" || true
        fail "failed to download Zero artifact"
    fi

    log "installing and activating Zero $version..."
    bs_stage_rec="$EXEC_DIR/stage-$op_id.env"
    rc=0
    activate_staged_generation "$stage" "$op_id" "$artifact_sha" "$panel_url" "$source_id" "$VERIFY_TIMEOUT" || rc=$?
    if [ "$rc" = "0" ]; then
        if [ "$enable_bbr" = "1" ]; then
            apply_bbr_sysctl || true
        fi
        if finalize_maintenance_terminal_state "$op_id" "kernel_update" "succeeded" "$bs_stage_rec" "$panel_url" "$source_id" "$connector_key" "Zero $version installed and healthy" ""; then
            log "Zero $version is running and connected to $panel_url (source_id=$source_id)"
            return 0
        fi
        fail "Zero $version activated but failed to persist local receipt"
    elif [ "$rc" = "2" ]; then
        finalize_maintenance_terminal_state "$op_id" "kernel_update" "rolled_back" "$bs_stage_rec" "$panel_url" "$source_id" "$connector_key" "health check failed; previous generation restored" "new Zero failed health check" || true
        fail "Zero $version failed health check; previous generation was restored"
    elif [ "$rc" = "3" ]; then
        finalize_maintenance_terminal_state "$op_id" "kernel_update" "rollback_failed" "$bs_stage_rec" "$panel_url" "$source_id" "$connector_key" "" "activation failed and rollback did not restore healthy Zero" || true
        fail "Zero $version activation failed and automatic rollback failed"
    else
        finalize_maintenance_terminal_state "$op_id" "kernel_update" "failed" "$bs_stage_rec" "$panel_url" "$source_id" "$connector_key" "" "validation or preflight failed before switching runtime" || true
        fail "Zero $version preflight/validation failed; current runtime untouched"
    fi
}

# Persist the full report, commit the local receipt, then deliver. Either
# the stage or the pending payload survives every interruption.
finalize_maintenance_terminal_state() {
    fmts_op_id="$1"
    fmts_kind="$2"
    fmts_state="$3"
    fmts_stage_rec="$4"
    fmts_panel_url="$5"
    fmts_source_id="$6"
    fmts_api_key="$7"
    fmts_msg="${8:-}"
    fmts_err="${9:-}"

    if [ -n "$fmts_stage_rec" ] && [ -r "$fmts_stage_rec" ] && [ "$(kv_get "$fmts_stage_rec" STAGE)" = switching ]; then
        warn "partial switch requires local recovery; refusing premature completion"
        return 1
    fi
    # Write-ahead the complete immutable payload. The executor lock serializes
    # this single slot. Recovery commits the same receipt before any delivery.
    if ! report_operation_status "$fmts_panel_url" "$fmts_source_id" "$fmts_api_key" "$fmts_op_id" "$fmts_state" "$fmts_msg" "$fmts_err" "$fmts_kind"; then
        warn "cannot persist report for operation $fmts_op_id; retaining stage"
        return 1
    fi
    if ! write_handoff_receipt "$fmts_op_id" "$fmts_kind" "$fmts_state"; then
        warn "failed to persist terminal receipt.json ($fmts_state) for operation $fmts_op_id; retaining stage record and deferring panel report"
        return 1
    fi
    if [ -n "$fmts_stage_rec" ]; then
        rm -f "$fmts_stage_rec"
    fi
    if [ -n "$fmts_panel_url" ] && [ -n "$fmts_source_id" ] && [ -n "$fmts_api_key" ]; then
        flush_pending_reports_unlocked "$fmts_panel_url" "$fmts_source_id" "$fmts_api_key" || true
    fi
    return 0
}

# Independent offline-capable local crash recovery from `$EXEC_DIR/stage-$op_id.env`.
# Runs BEFORE fetching any remote maintenance plan so network outages or expired
# plans NEVER cause already-switched or mid-rollback operations to report `failed`
# or repeat an already-completed restart!
recover_local_stage_unlocked() {
    rls_op_id="$1"
    rls_kind="$2"
    rls_stage_rec="$3"
    rls_panel_url="${4:-}"
    rls_source_id="${5:-}"
    rls_api_key="${6:-}"

    rls_stage="$(kv_get "$rls_stage_rec" STAGE)"
    rls_action="$(kv_get "$rls_stage_rec" ACTION)"
    [ -n "$rls_action" ] || rls_action="upgrade"
    rls_target_sha="$(kv_get "$rls_stage_rec" TARGET_SHA)"
    rls_target_ver="$(kv_get "$rls_stage_rec" TARGET_VERSION)"
    rls_target_cfg_sha="$(kv_get "$rls_stage_rec" TARGET_CONFIG_SHA)"
    rls_rb_target="$(kv_get "$rls_stage_rec" ROLLBACK_TARGET)"
    [ -n "$rls_panel_url" ] || rls_panel_url="$(kv_get "$rls_stage_rec" PANEL_URL)"
    [ -n "$rls_source_id" ] || rls_source_id="$(kv_get "$rls_stage_rec" SOURCE_ID)"

    log "recovering local durable stage '$rls_stage' (action=$rls_action) for operation $rls_op_id without remote plan fetch"

    case "$rls_stage" in
        activated)
            # Binary switch and restart ALREADY completed cleanly; finalize receipt & report without restarting again!
            if ! verify_zero_healthy "$rls_target_sha" 5 "$rls_target_cfg_sha" "$rls_target_ver"; then
                warn "operation $rls_op_id was previously activated, but Zero is currently unhealthy during recovery"
                return 1
            fi
            if ! finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "succeeded" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "Zero ${rls_target_ver:-target} activated and healthy (recovered)" ""; then
                return 1
            fi
            log "recovered operation $rls_op_id finalized as succeeded without duplicate restart"
            return 0
            ;;
        rolled_back)
            finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "rolled_back" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "previous generation restored (recovered)" "new binary failed health check" || return 1
            return 1
            ;;
        rollback_failed)
            finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "rollback_failed" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "" "automatic rollback failed (recovered)" || return 1
            return 1
            ;;
        switched)
            acquire_lock_file "$PUB_LOCK" 9 20 || {
                warn "failed to acquire publication lock $PUB_LOCK during switched recovery"
                return 1
            }
            if verify_zero_healthy "$rls_target_sha" "$VERIFY_TIMEOUT" "$rls_target_cfg_sha" "$rls_target_ver" "$(cat "$BACKUP_ROOT/$rls_op_id/old_instance" 2>/dev/null || true)"; then
                if [ -n "$rls_panel_url" ] && [ -n "$rls_source_id" ]; then
                    write_handoff_binding "$rls_panel_url" "$rls_source_id" || true
                fi
                write_stage_record "$rls_stage_rec" "activated" "$rls_action" "$rls_target_sha" "$rls_target_ver" "$rls_target_cfg_sha" "" "$rls_panel_url" "$rls_source_id" || true
                mkdir -p "$BACKUP_ROOT"
                printf '%s\n' "$rls_op_id" > "$BACKUP_ROOT/latest"
                release_lock_file "$PUB_LOCK" 9
                finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "succeeded" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "Zero ${rls_target_ver:-target} verified healthy after switch recovery" "" || return 1
                return 0
            fi
            warn "recovered switched operation $rls_op_id is unhealthy; initiating local offline rollback"
            write_stage_record "$rls_stage_rec" "rolling_back" "$rls_action" "$rls_target_sha" "$rls_target_ver" "$rls_target_cfg_sha" "$rls_op_id" "$rls_panel_url" "$rls_source_id" || true
            if rollback_generation_unlocked "$rls_op_id"; then
                write_stage_record "$rls_stage_rec" "rolled_back" "$rls_action" "$rls_target_sha" "$rls_target_ver" "$rls_target_cfg_sha" "$rls_op_id" "$rls_panel_url" "$rls_source_id" || true
                release_lock_file "$PUB_LOCK" 9
                finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "rolled_back" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "recovered switched generation failed health; previous generation restored" "new binary failed health check during recovery" || return 1
                return 1
            fi
            write_stage_record "$rls_stage_rec" "rollback_failed" "$rls_action" "$rls_target_sha" "$rls_target_ver" "$rls_target_cfg_sha" "$rls_op_id" "$rls_panel_url" "$rls_source_id" || true
            release_lock_file "$PUB_LOCK" 9
            finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "rollback_failed" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "" "recovered switched generation unhealthy and local rollback failed" || return 1
            return 1
            ;;
        switching|rolling_back)
            acquire_lock_file "$PUB_LOCK" 9 20 || {
                warn "failed to acquire publication lock $PUB_LOCK during rollback recovery"
                return 1
            }
            rls_rb_id="$rls_op_id"
            rls_rb_sha=""
            rls_rb_cfg_sha=""
            rls_rb_ver=""
            if [ "$rls_action" = "rollback" ]; then
                rls_rb_id="${rls_rb_target:-latest}"
                rls_rb_sha="$rls_target_sha"
                rls_rb_cfg_sha="$rls_target_cfg_sha"
                rls_rb_ver="$rls_target_ver"
            fi
            if rollback_generation_unlocked "$rls_rb_id" "$rls_rb_sha" "$rls_rb_cfg_sha" "$rls_rb_ver"; then
                if [ "$rls_action" = "rollback" ]; then
                    write_stage_record "$rls_stage_rec" "activated" "rollback" "$rls_target_sha" "$rls_target_ver" "$rls_target_cfg_sha" "$rls_rb_id" "$rls_panel_url" "$rls_source_id" || true
                    release_lock_file "$PUB_LOCK" 9
                    finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "succeeded" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "rolled back to backup $rls_rb_id (recovered)" "" || return 1
                    return 0
                fi
                write_stage_record "$rls_stage_rec" "rolled_back" "$rls_action" "$rls_target_sha" "$rls_target_ver" "$rls_target_cfg_sha" "$rls_rb_id" "$rls_panel_url" "$rls_source_id" || true
                release_lock_file "$PUB_LOCK" 9
                finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "rolled_back" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "previous generation restored during interrupted rollback recovery" "interrupted rollback recovered cleanly" || return 1
                return 1
            fi
            write_stage_record "$rls_stage_rec" "rollback_failed" "$rls_action" "$rls_target_sha" "$rls_target_ver" "$rls_target_cfg_sha" "$rls_rb_id" "$rls_panel_url" "$rls_source_id" || true
            release_lock_file "$PUB_LOCK" 9
            finalize_maintenance_terminal_state "$rls_op_id" "$rls_kind" "rollback_failed" "$rls_stage_rec" "$rls_panel_url" "$rls_source_id" "$rls_api_key" "" "interrupted rollback recovery failed" || return 1
            return 1
            ;;
        *)
            warn "unknown local stage '$rls_stage' in $rls_stage_rec; refusing to proceed"
            return 1
            ;;
    esac
}

cmd_maintain_unlocked() {
    EXECUTION_MODE=reverse
    op_id="${1:-}"
    kind="${2:-kernel_update}"
    is_canonical_op_id "$op_id" || fail "operation_id must be a canonical positive decimal integer"
    [ "$kind" = "kernel_update" ] || fail "unsupported maintenance kind: $kind"

    # Strict handoff validation BEFORE any network call or side effect:
    # Refuse corrupt receipts, ahead receipts (rec_id > op_id), mismatched requests,
    # or blocked earlier receipts without mutating receipt.json!
    acquire_handoff_lock 10 || {
        warn "failed to acquire handoff lock for operation $op_id"
        return 1
    }
    cmu_vrc=0
    validate_handoff_for_op_locked "$op_id" "$kind" || cmu_vrc=$?
    release_handoff_lock
    if [ "$cmu_vrc" = "2" ]; then
        return 1
    fi
    if [ "$cmu_vrc" = "3" ]; then
        log "operation $op_id already reached terminal state ($VHO_REC_STATE); skipping duplicate execution"
        rm -f "$EXEC_DIR/stage-$op_id.env"
        flush_pending_reports_unlocked || true
        return 0
    fi

    panel_url=""
    ZBOARD_PANEL_URL=""
    ZBOARD_SOURCE_ID=""
    ZERO_PANEL_API_KEY=""
    if [ -r "$PANEL_ENV" ]; then
        read_panel_env
        panel_url="${ZBOARD_PANEL_URL%/}"
    fi
    if [ -r "$ZERO_ENV" ]; then
        read_connector_key
    fi

    # Independent offline crash-recovery check BEFORE touching remote /plan:
    # If this operation already crossed the switch/rollback boundary, recover
    # locally using stage-$op_id.env + backups without depending on panel connectivity!
    stage_rec="$EXEC_DIR/stage-$op_id.env"
    if [ -r "$stage_rec" ]; then
        recover_local_stage_unlocked "$op_id" "$kind" "$stage_rec" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY"
        return $?
    fi

    [ -n "$panel_url" ] && [ -n "$ZBOARD_SOURCE_ID" ] || fail "missing $PANEL_ENV"
    [ -n "$ZERO_PANEL_API_KEY" ] || fail "missing $ZERO_ENV"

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

    plan_code="$(http_get_to_file_status "$panel_url/api/zero/maintenance/operations/$op_id/plan?format=env" "$stage/plan.env" "Bearer $ZERO_PANEL_API_KEY" "$ZBOARD_SOURCE_ID" || true)"
    case "$plan_code" in
        2??) ;;
        401|403|404|409|410)
            rm -rf "$stage"
            finalize_maintenance_terminal_state "$op_id" "$kind" "failed" "" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "" "maintenance plan rejected or expired (HTTP $plan_code)" || true
            return 1
            ;;
        *)
            rm -rf "$stage"
            warn "transient error fetching maintenance plan for operation $op_id (HTTP ${plan_code:-000}); keeping running state for retry"
            return 1
            ;;
    esac

    action="$(kv_get "$stage/plan.env" ACTION)"
    version="$(kv_get "$stage/plan.env" DESIRED_VERSION)"
    desired_sha="$(kv_get "$stage/plan.env" DESIRED_SHA256)"
    desired_cfg_sha="$(kv_get "$stage/plan.env" CONFIG_SHA256)"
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
            finalize_maintenance_terminal_state "$op_id" "$kind" "rollback_failed" "" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "" "failed to acquire publication lock" || true
            return 1
        }
        write_stage_record "$stage_rec" "rolling_back" "rollback" "$desired_sha" "$version" "$desired_cfg_sha" "$target_id" "$panel_url" "$ZBOARD_SOURCE_ID" || { release_lock_file "$PUB_LOCK" 9; return 1; }
        if rollback_generation_unlocked "$target_id" "$desired_sha" "$desired_cfg_sha" "$version"; then
            write_stage_record "$stage_rec" "activated" "rollback" "$desired_sha" "$version" "$desired_cfg_sha" "$target_id" "$panel_url" "$ZBOARD_SOURCE_ID" || true
            release_lock_file "$PUB_LOCK" 9
            rm -rf "$stage"
            if ! finalize_maintenance_terminal_state "$op_id" "$kind" "succeeded" "$stage_rec" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "rolled back to backup $target_id" ""; then
                return 1
            fi
            log "rollback to $target_id succeeded"
            return 0
        fi
        write_stage_record "$stage_rec" "rollback_failed" "rollback" "$desired_sha" "$version" "$desired_cfg_sha" "$target_id" "$panel_url" "$ZBOARD_SOURCE_ID" || true
        release_lock_file "$PUB_LOCK" 9
        rm -rf "$stage"
        finalize_maintenance_terminal_state "$op_id" "$kind" "rollback_failed" "$stage_rec" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "" "failed to restore and verify backup $target_id" || true
        return 1
    fi

    if [ -z "$artifact_url" ] || [ -z "$desired_sha" ] || [ -z "$runtime_b64" ]; then
        rm -rf "$stage"
        finalize_maintenance_terminal_state "$op_id" "$kind" "failed" "" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "" "maintenance plan missing artifact or runtime config" || true
        return 1
    fi

    if ! decode_b64_to_file "$runtime_b64" "$stage/runtime.json" 0600; then
        rm -rf "$stage"
        finalize_maintenance_terminal_state "$op_id" "$kind" "failed" "" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "" "invalid runtime config encoding" || true
        return 1
    fi

    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "downloading Zero $version" || true

    art_code="$(http_get_to_file_status "$artifact_url" "$stage/zero" "Bearer $ZERO_PANEL_API_KEY" "$ZBOARD_SOURCE_ID" || true)"
    case "$art_code" in
        2??) ;;
        401|403|404|409|410)
            rm -rf "$stage"
            finalize_maintenance_terminal_state "$op_id" "$kind" "failed" "" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "" "Zero $version artifact rejected or expired (HTTP $art_code)" || true
            return 1
            ;;
        *)
            rm -rf "$stage"
            warn "transient error downloading Zero $version binary (HTTP ${art_code:-000}); keeping running state for retry"
            return 1
            ;;
    esac

    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "activating and verifying Zero $version" || true

    rc=0
    activate_staged_generation "$stage" "$op_id" "$desired_sha" "$panel_url" "$ZBOARD_SOURCE_ID" "$VERIFY_TIMEOUT" || rc=$?
    rm -rf "$stage"
    case "$rc" in
        4) warn "interrupted switch; keeping recoverable stage"; return 1 ;;
        0)
            if ! finalize_maintenance_terminal_state "$op_id" "$kind" "succeeded" "$stage_rec" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "Zero $version activated and healthy" ""; then
                return 1
            fi
            log "operation $op_id succeeded (Zero $version)"
            return 0
            ;;
        2)
            finalize_maintenance_terminal_state "$op_id" "$kind" "rolled_back" "$stage_rec" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "Zero $version failed health check; previous generation restored" "new binary failed health check" || true
            warn "operation $op_id rolled back cleanly"
            return 1
            ;;
        3)
            finalize_maintenance_terminal_state "$op_id" "$kind" "rollback_failed" "$stage_rec" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "" "Zero $version activation failed and automatic rollback failed" || true
            warn "operation $op_id rollback failed"
            return 1
            ;;
        *)
            finalize_maintenance_terminal_state "$op_id" "$kind" "failed" "$stage_rec" "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "" "preflight or config validation failed; current Zero unchanged" || true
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
    flush_pending_reports_unlocked || return 1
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

    # Never overwrite a terminal report that is awaiting acknowledgement.
    flush_pending_reports_unlocked || return 1

    if [ ! -e "$REQUEST_FILE" ] && [ ! -L "$REQUEST_FILE" ]; then
        return 0
    fi
    if ! is_valid_handoff_json_file "$REQUEST_FILE"; then
        warn "corrupt or invalid $REQUEST_FILE; refusing to process handoff"
        return 1
    fi

    cph_id=""
    cph_kind=""
    acquire_handoff_lock 10 || fail "failed to acquire handoff lock"
    cph_id="$(json_field "$REQUEST_FILE" operation_id)"
    cph_kind="$(json_field "$REQUEST_FILE" kind)"
    if ! is_canonical_op_id "$cph_id" || [ "$cph_kind" != "kernel_update" ]; then
        release_handoff_lock
        warn "ignoring invalid request in $REQUEST_FILE (operation_id=$cph_id kind=$cph_kind)"
        return 1
    fi
    cph_vrc=0
    validate_handoff_for_op_locked "$cph_id" "$cph_kind" || cph_vrc=$?
    release_handoff_lock

    if [ "$cph_vrc" = "2" ]; then
        return 1
    fi
    if [ "$cph_vrc" = "3" ]; then
        log "operation $cph_id already reached terminal state ($VHO_REC_STATE); skipping duplicate execution"
        rm -f "$EXEC_DIR/stage-$cph_id.env"
        return 0
    fi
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
