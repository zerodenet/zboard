#!/bin/sh
# Unified Zero node installer, reverse-control maintenance executor, and rollback utility.
# Managed by ZBoard. Designed to be readable, auditable, modifiable, and standalone-usable.
#
# Subcommands:
#   install         [--panel-url URL --node-id ID --bootstrap-token TOKEN]
#                   [--stage-dir DIR --operation-id ID --expected-sha SHA [--panel-url URL] [--source-id ID] [--enable-bbr]]
#   process-handoff Process pending Zero maintenance handoff requests under /var/lib/zerodenet/maintenance/requests
#   maintain        <operation_id> [kind]
#   rollback        <operation_id|latest>
#   apply-bbr
#   status          [operation_id]
#
# Environment overrides (mainly for isolated testing):
#   ZERO_MANAGE_ROOT         Root filesystem prefix (default: empty / real root)
#   ZERO_SYSTEMCTL_BIN       systemctl executable (default: systemctl)
#   ZERO_CONTROL_SOCKET      Zero control socket path (default: /run/zerodenet/control.sock)
#   ZERO_VERIFY_TIMEOUT      Seconds to wait for zero health check (default: 30)
#   ZERO_CURL_INSECURE       Set to 1 to pass -k to curl (self-signed dev/intranet TLS)
#   ZERO_SKIP_ROOT_CHECK     Set to 1 in unprivileged container test harness only
#   ZERO_SKIP_PLATFORM_CHECK Set to 1 in non-Linux isolated test harness only
set -eu

ROOT="${ZERO_MANAGE_ROOT:-}"
SYSTEMCTL="${ZERO_SYSTEMCTL_BIN:-systemctl}"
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
MAINT_DIR="$VAR_DIR/maintenance"
MAINT_REQ_DIR="$MAINT_DIR/requests"
MAINT_STATUS_DIR="$MAINT_DIR/status"
PUB_LOCK="$VAR_DIR/config-publication.lock"
MAINT_LOCK="$VAR_DIR/maintenance.lock"
EVENT_OUTBOX="$VAR_DIR/event-outbox.jsonl"
EVENT_OWNER_FILE="$VAR_DIR/zboard-event-state.owner"
UNIT_DIR="$ROOT/etc/systemd/system"
ZERO_UNIT="$UNIT_DIR/zero.service"
MAINT_PATH_UNIT="$UNIT_DIR/zboard-zero-maintenance.path"
MAINT_SVC_UNIT="$UNIT_DIR/zboard-zero-maintenance.service"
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

acquire_lock_file() {
    lock_file="$1"
    fd="$2"
    wait_secs="$3"
    if command -v flock >/dev/null 2>&1; then
        eval "exec $fd>\"\$lock_file\""
        flock -w "$wait_secs" "$fd"
        return $?
    fi
    lock_dir="${lock_file}.d"
    waited=0
    while ! mkdir "$lock_dir" 2>/dev/null; do
        if [ "$waited" -ge "$wait_secs" ]; then
            return 1
        fi
        sleep 1
        waited=$((waited + 1))
    done
    return 0
}

release_lock_file() {
    lock_file="$1"
    if ! command -v flock >/dev/null 2>&1; then
        rmdir "${lock_file}.d" 2>/dev/null || true
    fi
}

atomic_symlink_replace() {
    target="$1"
    link_path="$2"
    tmp_link="${link_path}.next.$$"
    rm -f "$tmp_link"
    if ln -sfn "$target" "$tmp_link" 2>/dev/null && mv -Tf "$tmp_link" "$link_path" 2>/dev/null; then
        return 0
    fi
    rm -f "$tmp_link"
    ln -sfn "$target" "$link_path"
}

detect_os() {
    if [ -r /etc/os-release ]; then
        os_id=$(awk -F= '$1=="ID"{gsub(/"/,"",$2); print $2; exit}' /etc/os-release 2>/dev/null || true)
        os_ver=$(awk -F= '$1=="VERSION_ID"{gsub(/"/,"",$2); print $2; exit}' /etc/os-release 2>/dev/null || true)
        printf '%s %s' "${os_id:-linux}" "${os_ver:-unknown}"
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

http_get_to_file() {
    url="$1"
    out="$2"
    auth_header="${3:-}"
    source_id="${4:-}"
    if command -v curl >/dev/null 2>&1; then
        set -- -fsSL --connect-timeout 15 --max-time 180
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" -k
        [ -n "$auth_header" ] && set -- "$@" -H "Authorization: $auth_header"
        [ -n "$source_id" ] && set -- "$@" -H "X-Zero-Source-Id: $source_id"
        curl "$@" -o "$out" "$url"
    elif command -v wget >/dev/null 2>&1; then
        set -- -q -T 180
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" --no-check-certificate
        [ -n "$auth_header" ] && set -- "$@" --header="Authorization: $auth_header"
        [ -n "$source_id" ] && set -- "$@" --header="X-Zero-Source-Id: $source_id"
        wget "$@" -O "$out" "$url"
    else
        fail "neither curl nor wget is available"
    fi
}

http_post_kv() {
    url="$1"
    body="$2"
    out="$3"
    auth_header="${4:-}"
    source_id="${5:-}"
    if command -v curl >/dev/null 2>&1; then
        set -- -fsSL --connect-timeout 15 --max-time 60 -X POST -H "Content-Type: text/plain; charset=utf-8"
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" -k
        [ -n "$auth_header" ] && set -- "$@" -H "Authorization: $auth_header"
        [ -n "$source_id" ] && set -- "$@" -H "X-Zero-Source-Id: $source_id"
        curl "$@" --data-binary "$body" -o "$out" "$url"
    elif command -v wget >/dev/null 2>&1; then
        set -- -q -T 60 --header="Content-Type: text/plain; charset=utf-8" --post-data="$body"
        [ "$CURL_INSECURE" = "1" ] && set -- "$@" --no-check-certificate
        [ -n "$auth_header" ] && set -- "$@" --header="Authorization: $auth_header"
        [ -n "$source_id" ] && set -- "$@" --header="X-Zero-Source-Id: $source_id"
        wget "$@" -O "$out" "$url"
    else
        fail "neither curl nor wget is available"
    fi
}

kv_get() {
    file="$1"
    key="$2"
    awk -F= -v k="$key" '$1==k { sub(/^[^=]*=/, ""); print; exit }' "$file" 2>/dev/null || true
}

decode_b64_to_file() {
    b64="$1"
    dest="$2"
    mode="$3"
    if [ -z "$b64" ]; then
        return 1
    fi
    printf '%s' "$b64" | base64 -d > "$dest"
    chmod "$mode" "$dest"
}

json_escape() {
    printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g' | tr '\n\r\t' '   '
}

unix_now_ms() {
    unm_sec="$(date +%s 2>/dev/null || printf '0')"
    case "$unm_sec" in
        ''|*[!0-9]*) printf '0' ;;
        *) printf '%s000' "$unm_sec" ;;
    esac
}

detect_installed_version() {
    if [ -x "$BIN_PATH" ]; then
        "$BIN_PATH" build_info 2>/dev/null | awk -F': ' '$1=="build_id"{print $2; exit}' | sed 's/^v//' || true
    fi
}

# Write executor status in the exact schema read by Zero's `maintenance.status`:
#   <handoff_dir>/status/<operation_id>.json
#   {operation_id, kind, state, updated_at_unix_ms, message, target_version, current_version}
write_maintenance_status() {
    wms_op_id="$1"
    wms_kind="$2"
    wms_state="$3"
    wms_msg="${4:-}"
    wms_err="${5:-}"
    wms_target_ver="${6:-}"
    install -d -m 0755 "$MAINT_DIR" "$MAINT_REQ_DIR" "$MAINT_STATUS_DIR"
    wms_ts_ms="$(unix_now_ms)"
    wms_cur_ver="$(detect_installed_version)"
    wms_combined_msg="$wms_msg"
    if [ -n "$wms_err" ]; then
        if [ -n "$wms_combined_msg" ]; then
            wms_combined_msg="$wms_combined_msg ($wms_err)"
        else
            wms_combined_msg="$wms_err"
        fi
    fi
    wms_extra=""
    if [ -n "$wms_target_ver" ]; then
        wms_extra=$(printf '%s,"target_version":"%s"' "$wms_extra" "$(json_escape "$wms_target_ver")")
    fi
    if [ -n "$wms_cur_ver" ]; then
        wms_extra=$(printf '%s,"current_version":"%s"' "$wms_extra" "$(json_escape "$wms_cur_ver")")
    fi
    wms_payload=$(printf '{"operation_id":"%s","kind":"%s","state":"%s","updated_at_unix_ms":%s,"message":"%s"%s}\n' \
        "$(json_escape "$wms_op_id")" \
        "$(json_escape "$wms_kind")" \
        "$(json_escape "$wms_state")" \
        "$wms_ts_ms" \
        "$(json_escape "$wms_combined_msg")" \
        "$wms_extra")
    wms_tmp="$MAINT_STATUS_DIR/.$wms_op_id.json.tmp.$$"
    printf '%s' "$wms_payload" > "$wms_tmp"
    chmod 0644 "$wms_tmp"
    mv -f "$wms_tmp" "$MAINT_STATUS_DIR/$wms_op_id.json"
    cp -f "$MAINT_STATUS_DIR/$wms_op_id.json" "$wms_tmp"
    mv -f "$wms_tmp" "$MAINT_STATUS_DIR/latest.json"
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
    wpe_tmp="$ETC_DIR/.panel.env.tmp.$$"
    printf 'ZBOARD_PANEL_URL=%s\nZBOARD_SOURCE_ID=%s\n' "$wpe_url" "$wpe_source" > "$wpe_tmp"
    chmod 0600 "$wpe_tmp"
    mv -f "$wpe_tmp" "$PANEL_ENV"
}

write_maintenance_systemd_units() {
    install -d -m 0755 "$UNIT_DIR" "$MAINT_DIR" "$MAINT_REQ_DIR" "$MAINT_STATUS_DIR"
    cat > "$MAINT_PATH_UNIT.tmp.$$" <<'EOF'
[Unit]
Description=Watch Zero maintenance handoff requests

[Path]
DirectoryNotEmpty=/var/lib/zerodenet/maintenance/requests
Unit=zboard-zero-maintenance.service

[Install]
WantedBy=multi-user.target
EOF
    chmod 0644 "$MAINT_PATH_UNIT.tmp.$$"
    mv -f "$MAINT_PATH_UNIT.tmp.$$" "$MAINT_PATH_UNIT"

    cat > "$MAINT_SVC_UNIT.tmp.$$" <<'EOF'
[Unit]
Description=ZBoard Zero maintenance handoff executor
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=root
ExecStart=/usr/local/sbin/zboard-zero-manage process-handoff
EOF
    chmod 0644 "$MAINT_SVC_UNIT.tmp.$$"
    mv -f "$MAINT_SVC_UNIT.tmp.$$" "$MAINT_SVC_UNIT"
    rm -f "$LEGACY_MAINT_UNIT"
}

write_systemd_units() {
    install -d -m 0755 "$UNIT_DIR"
    cat > "$ZERO_UNIT.tmp.$$" <<'EOF'
[Unit]
Description=Zero network kernel
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
EnvironmentFile=/etc/zerodenet/zero.env
RuntimeDirectory=zerodenet
RuntimeDirectoryMode=0750
ExecStart=/usr/local/bin/zero run --control-socket /run/zerodenet/control.sock /etc/zerodenet/current.json
Restart=on-failure
RestartSec=3s
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
EOF
    chmod 0644 "$ZERO_UNIT.tmp.$$"
    mv -f "$ZERO_UNIT.tmp.$$" "$ZERO_UNIT"

    write_maintenance_systemd_units
}

install_self_script() {
    src="$1"
    install -d -m 0755 "$ROOT/usr/local/sbin"
    if [ -n "$src" ] && [ -r "$src" ] && [ "$src" != "$MANAGE_PATH" ]; then
        install -m 0755 "$src" "$MANAGE_PATH.tmp.$$"
        mv -f "$MANAGE_PATH.tmp.$$" "$MANAGE_PATH"
    fi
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
    vzh_timeout="${2:-30}"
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

apply_bbr_sysctl() {
    require_root
    [ "$(uname -s)" = "Linux" ] || fail "BBR is only supported on Linux"
    command -v sysctl >/dev/null 2>&1 || fail "sysctl not found"
    available="$(sysctl -n net.ipv4.tcp_available_congestion_control 2>/dev/null || true)"
    if ! printf '%s\n' "$available" | tr ' ' '\n' | grep -qx bbr; then
        if command -v modprobe >/dev/null 2>&1; then
            modprobe tcp_bbr >/dev/null 2>&1 || true
        fi
        available="$(sysctl -n net.ipv4.tcp_available_congestion_control 2>/dev/null || true)"
    fi
    if ! printf '%s\n' "$available" | tr ' ' '\n' | grep -qx bbr; then
        warn "kernel does not provide tcp_bbr; skipping BBR activation"
        return 1
    fi
    target="$ROOT/etc/sysctl.d/99-zboard-bbr.conf"
    install -d -m 0755 "$ROOT/etc/sysctl.d"
    tmp="$(mktemp "$ROOT/etc/sysctl.d/.99-zboard-bbr.conf.XXXXXX")"
    printf '%s\n' \
        '# Managed by zboard. Manual changes may be replaced by the BBR system action.' \
        'net.core.default_qdisc = fq' \
        'net.ipv4.tcp_congestion_control = bbr' > "$tmp"
    chmod 0644 "$tmp"
    mv -f "$tmp" "$target"
    sysctl -w net.core.default_qdisc=fq >/dev/null
    sysctl -w net.ipv4.tcp_congestion_control=bbr >/dev/null
    log "BBR enabled (qdisc=fq, congestion_control=bbr)"
}

# Core atomic staged installer/upgrader shared by bootstrap install, SSH install,
# and reverse-control-link maintenance.
activate_staged_generation() {
    act_stage="$1"
    act_op_id="$2"
    act_expected_sha="$3"
    act_panel_url="${4:-}"
    act_source_id="${5:-}"
    act_verify_timeout="${6:-$VERIFY_TIMEOUT}"

    act_generation="$GEN_DIR/$act_op_id.json"
    act_backup="$BACKUP_ROOT/$act_op_id"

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
    act_runtime_src="$act_stage/runtime.json"
    if ! act_val_out=$("$act_stage/zero" validate "$act_runtime_src" 2>&1); then
        if [ -r "$act_stage/runtime.compat.json" ] && printf '%s\n' "$act_val_out" | grep -qi 'maintenance'; then
            warn "target Zero binary does not support api.maintenance; falling back to compatibility runtime config"
            act_runtime_src="$act_stage/runtime.compat.json"
            if ! "$act_stage/zero" validate "$act_runtime_src" >/dev/null; then
                printf 'ZBOARD_CONFIG_VALIDATION_REJECTED_CURRENT_UNCHANGED\n' >&2
                return 1
            fi
        else
            printf '%s\n' "$act_val_out" >&2
            printf 'ZBOARD_CONFIG_VALIDATION_REJECTED_CURRENT_UNCHANGED\n' >&2
            return 1
        fi
    fi

    install -d -m 0755 "$ROOT/usr/local/bin" "$GEN_DIR" "$BACKUP_ROOT" "$MAINT_DIR" "$MAINT_REQ_DIR" "$MAINT_STATUS_DIR" "$ROOT/usr/local/sbin" || return 1
    acquire_lock_file "$PUB_LOCK" 9 20 || {
        warn "failed to acquire publication lock $PUB_LOCK"
        return 1
    }

    install -d -m 0700 "$act_backup"
    act_had_bin=0; act_had_env=0; act_had_service=0; act_old_active=0; act_old_enabled=0
    backup_current_configuration "$act_backup"
    if [ -f "$BIN_PATH" ]; then cp -a "$BIN_PATH" "$act_backup/zero"; act_had_bin=1; fi
    if [ -f "$ZERO_ENV" ]; then cp -a "$ZERO_ENV" "$act_backup/zero.env"; act_had_env=1; fi
    if [ -f "$ZERO_UNIT" ]; then cp -a "$ZERO_UNIT" "$act_backup/zero.service"; act_had_service=1; fi
    if "$SYSTEMCTL" is-active --quiet zero >/dev/null 2>&1; then act_old_active=1; fi
    if "$SYSTEMCTL" is-enabled --quiet zero >/dev/null 2>&1; then act_old_enabled=1; fi
    printf '%s\n' "$act_had_bin" > "$act_backup/had_bin"
    printf '%s\n' "$act_had_env" > "$act_backup/had_env"
    printf '%s\n' "$act_had_service" > "$act_backup/had_service"
    printf '%s\n' "$act_old_active" > "$act_backup/old_active"
    printf '%s\n' "$act_old_enabled" > "$act_backup/old_enabled"

    # Optional event-state owner marker (preserve on same panel+source, isolate on foreign owner)
    if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
        act_owner_hash="$(printf '["%s/api/zero/events","%s"]' "${act_panel_url%/}" "$act_source_id" | sha256sum | awk '{print $1}')"
        if [ -f "$EVENT_OWNER_FILE" ] && [ "$(cat "$EVENT_OWNER_FILE")" != "$act_owner_hash" ]; then
            cp -p "$EVENT_OWNER_FILE" "$act_backup/event-state.owner"
            if [ -f "$EVENT_OUTBOX" ]; then
                "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
                mv "$EVENT_OUTBOX" "$act_backup/event-state.outbox"
            fi
        fi
        printf '%s\n' "$act_owner_hash" > "$EVENT_OWNER_FILE.next"
        chmod 0600 "$EVENT_OWNER_FILE.next"
        mv -f "$EVENT_OWNER_FILE.next" "$EVENT_OWNER_FILE"
    fi

    install -m 0755 "$act_stage/zero" "$BIN_PATH.next"
    mv -f "$BIN_PATH.next" "$BIN_PATH"
    install -m 0600 "$act_runtime_src" "$act_generation"
    if [ -f "$act_stage/zero.env" ]; then
        install -m 0600 "$act_stage/zero.env" "$ZERO_ENV"
    fi
    if [ -f "$act_stage/zero.service" ]; then
        install -d -m 0755 "$UNIT_DIR"
        install -m 0644 "$act_stage/zero.service" "$ZERO_UNIT"
        write_maintenance_systemd_units
    else
        write_systemd_units
    fi
    if [ -n "$act_panel_url" ] && [ -n "$act_source_id" ]; then
        write_panel_env "$act_panel_url" "$act_source_id"
    fi
    if [ -f "$act_stage/cleanup-zero-node.sh" ]; then
        install -m 0755 "$act_stage/cleanup-zero-node.sh" "$CLEANUP_PATH"
    fi
    if [ -f "$act_stage/zero-node-manage.sh" ]; then
        install -m 0755 "$act_stage/zero-node-manage.sh" "$MANAGE_PATH.tmp.$$"
        mv -f "$MANAGE_PATH.tmp.$$" "$MANAGE_PATH"
    fi

    atomic_symlink_replace "$act_generation" "$CURRENT_LINK"

    "$SYSTEMCTL" daemon-reload
    "$SYSTEMCTL" enable zero >/dev/null 2>&1 || true
    "$SYSTEMCTL" enable --now zboard-zero-maintenance.path >/dev/null 2>&1 || "$SYSTEMCTL" enable zboard-zero-maintenance.path >/dev/null 2>&1 || true
    if ! "$SYSTEMCTL" restart zero || ! verify_zero_healthy "$act_expected_sha" "$act_verify_timeout"; then
        warn "new Zero generation failed health verification; attempting automatic rollback"
        if rollback_generation_unlocked "$act_op_id"; then
            release_lock_file "$PUB_LOCK"
            printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
            return 2
        fi
        release_lock_file "$PUB_LOCK"
        printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
        return 3
    fi

    printf '%s\n' "$act_op_id" > "$BACKUP_ROOT/latest"
    release_lock_file "$PUB_LOCK"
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
        release_lock_file "$PUB_LOCK"
        fail "rollback for operation $op_id failed"
    fi
    release_lock_file "$PUB_LOCK"
    printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
}

report_operation_status() {
    ros_panel_url="$1"
    ros_source_id="$2"
    ros_api_key="$3"
    ros_op_id="$4"
    ros_status="$5"
    ros_message="${6:-}"
    ros_err="${7:-}"

    ros_ver=""
    ros_sha=""
    ros_cfg_sha=""
    if [ -x "$BIN_PATH" ]; then
        ros_ver=$("$BIN_PATH" build_info 2>/dev/null | awk -F': ' '$1=="build_id"{print $2; exit}' || true)
        ros_sha=$(sha256sum "$BIN_PATH" 2>/dev/null | awk '{print $1}' || true)
    fi
    if [ -f "$CURRENT_LINK" ]; then
        ros_cfg_sha=$(sha256sum "$CURRENT_LINK" 2>/dev/null | awk '{print $1}' || true)
    fi
    ros_body=$(printf 'status=%s\nmessage=%s\nerror=%s\nplatform_os=%s\narchitecture=%s\nlibc=%s\ninstalled_version=%s\ninstalled_sha256=%s\napplied_config_sha256=%s\n' \
        "$ros_status" \
        "$(printf '%s' "$ros_message" | tr '\n\r' '  ')" \
        "$(printf '%s' "$ros_err" | tr '\n\r' '  ')" \
        "$(detect_os)" \
        "$(detect_arch)" \
        "$(detect_libc)" \
        "$ros_ver" \
        "$ros_sha" \
        "$ros_cfg_sha")
    ros_tmp="$(mktemp)"
    http_post_kv "${ros_panel_url%/}/api/zero/maintenance/operations/$ros_op_id/report" "$ros_body" "$ros_tmp" "Bearer $ros_api_key" "$ros_source_id" >/dev/null 2>&1 || true
    rm -f "$ros_tmp"
}

cmd_install() {
    require_root
    require_linux_x86_64

    panel_url=""
    node_id=""
    bootstrap_token=""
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

    # Mode A: Pre-staged local/SSH installation (reused by SSH KernelInstaller).
    if [ -n "$stage_dir" ]; then
        [ -n "$operation_id" ] || fail "--operation-id is required with --stage-dir"
        [ -n "$expected_sha" ] || fail "--expected-sha is required with --stage-dir"
        install_self_script "$self_script"
        activate_staged_generation "$stage_dir" "$operation_id" "$expected_sha" "$panel_url" "$source_id" "$VERIFY_TIMEOUT"
        if [ "$enable_bbr" = "1" ]; then
            apply_bbr_sysctl || true
        fi
        return 0
    fi

    # Mode B: One-line panel bootstrap installation (免 SSH).
    [ -n "$panel_url" ] || fail "--panel-url is required"
    [ -n "$bootstrap_token" ] || fail "--bootstrap-token is required"
    panel_url="${panel_url%/}"

    stage="$(mktemp -d "${TMPDIR:-/tmp}/zboard-zero-bootstrap.XXXXXX")"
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
    http_post_kv "$panel_url/api/zero/bootstrap/redeem?format=env" "$redeem_req" "$stage/bundle.env" "Bearer $bootstrap_token" "" \
        || fail "failed to redeem bootstrap token (expired, already used, or panel unreachable)"

    op_id="$(kv_get "$stage/bundle.env" OPERATION_ID)"
    source_id="$(kv_get "$stage/bundle.env" SOURCE_ID)"
    version="$(kv_get "$stage/bundle.env" VERSION)"
    artifact_url="$(kv_get "$stage/bundle.env" ARTIFACT_URL)"
    artifact_sha="$(kv_get "$stage/bundle.env" ARTIFACT_SHA256)"
    connector_key="$(kv_get "$stage/bundle.env" CONNECTOR_KEY)"
    bundle_bbr="$(kv_get "$stage/bundle.env" ENABLE_BBR)"
    runtime_b64="$(kv_get "$stage/bundle.env" RUNTIME_CONFIG_B64)"
    runtime_compat_b64="$(kv_get "$stage/bundle.env" RUNTIME_CONFIG_COMPAT_B64)"
    cleanup_b64="$(kv_get "$stage/bundle.env" CLEANUP_SCRIPT_B64)"
    manage_b64="$(kv_get "$stage/bundle.env" MANAGE_SCRIPT_B64)"

    [ -n "$op_id" ] && [ -n "$source_id" ] && [ -n "$artifact_url" ] && [ -n "$artifact_sha" ] && [ -n "$connector_key" ] \
        || fail "bootstrap bundle from panel was incomplete"
    [ "$bundle_bbr" = "1" ] && enable_bbr="1"

    decode_b64_to_file "$runtime_b64" "$stage/runtime.json" 0600 || fail "invalid runtime configuration in bootstrap bundle"
    if [ -n "$runtime_compat_b64" ]; then
        decode_b64_to_file "$runtime_compat_b64" "$stage/runtime.compat.json" 0600 || true
    fi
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

    write_maintenance_status "$op_id" "kernel_update" "running" "downloading Zero $version" "" "$version"
    report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "running" "downloading Zero $version"

    log "downloading Zero $version ($artifact_sha)..."
    http_get_to_file "$artifact_url" "$stage/zero" "Bearer $connector_key" "$source_id" \
        || {
            write_maintenance_status "$op_id" "kernel_update" "failed" "" "failed to download Zero artifact" "$version"
            report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "failed" "" "failed to download Zero artifact"
            fail "failed to download Zero artifact"
        }

    log "installing and activating Zero $version..."
    rc=0
    activate_staged_generation "$stage" "$op_id" "$artifact_sha" "$panel_url" "$source_id" "$VERIFY_TIMEOUT" || rc=$?
    if [ "$rc" = "0" ]; then
        if [ "$enable_bbr" = "1" ]; then
            apply_bbr_sysctl || true
        fi
        write_maintenance_status "$op_id" "kernel_update" "succeeded" "Zero $version installed and healthy" "" "$version"
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "succeeded" "Zero $version installed and healthy"
        log "Zero $version is running and connected to $panel_url (source_id=$source_id)"
        return 0
    elif [ "$rc" = "2" ]; then
        write_maintenance_status "$op_id" "kernel_update" "rolled_back" "health check failed; previous generation restored" "new Zero failed health check" "$version"
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "rolled_back" "health check failed; previous generation restored" "new Zero failed health check"
        fail "Zero $version failed health check; previous generation was restored"
    elif [ "$rc" = "3" ]; then
        write_maintenance_status "$op_id" "kernel_update" "rollback_failed" "" "activation failed and rollback did not restore healthy Zero" "$version"
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "rollback_failed" "" "activation failed and rollback did not restore healthy Zero"
        fail "Zero $version activation failed and automatic rollback failed"
    else
        write_maintenance_status "$op_id" "kernel_update" "failed" "" "validation or preflight failed before switching runtime" "$version"
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "failed" "" "validation or preflight failed before switching runtime"
        fail "Zero $version preflight/validation failed; current runtime untouched"
    fi
}

cleanup_handoff_request() {
    chr_op_id="$1"
    rm -f "$MAINT_REQ_DIR/$chr_op_id.json"
}

read_recorded_maintenance_state() {
    rrms_file="$1"
    if [ ! -r "$rrms_file" ]; then
        return 0
    fi
    rrms_val=$(sed -n 's/.*"state"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$rrms_file" | head -n 1)
    if [ -z "$rrms_val" ]; then
        rrms_val=$(sed -n 's/.*"status"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$rrms_file" | head -n 1)
    fi
    printf '%s' "$rrms_val"
}

cmd_maintain_unlocked() {
    op_id="${1:-}"
    kind="${2:-kernel_update}"
    case "$op_id" in
        ''|*[!0-9]*) fail "operation_id must be a canonical positive decimal integer" ;;
    esac

    # Idempotency guard: if this exact operation_id already finished, re-report and exit 0.
    prev_state="$(read_recorded_maintenance_state "$MAINT_STATUS_DIR/$op_id.json")"
    case "$prev_state" in
        succeeded|rolled_back|failed|rollback_failed)
            log "operation $op_id already reached terminal state ($prev_state); skipping duplicate execution"
            cleanup_handoff_request "$op_id"
            if [ -r "$PANEL_ENV" ] && [ -r "$ZERO_ENV" ]; then
                read_panel_env
                read_connector_key
                report_operation_status "$ZBOARD_PANEL_URL" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "$prev_state" "idempotent replay of terminal state"
            fi
            return 0
            ;;
    esac

    read_panel_env
    read_connector_key
    panel_url="${ZBOARD_PANEL_URL%/}"

    write_maintenance_status "$op_id" "$kind" "running" "fetching maintenance plan"
    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "fetching maintenance plan"

    stage="$(mktemp -d "${TMPDIR:-/tmp}/zboard-zero-maint.XXXXXX")"

    if ! http_get_to_file "$panel_url/api/zero/maintenance/operations/$op_id/plan?format=env" "$stage/plan.env" "Bearer $ZERO_PANEL_API_KEY" "$ZBOARD_SOURCE_ID"; then
        rm -rf "$stage"
        write_maintenance_status "$op_id" "$kind" "failed" "" "failed to fetch maintenance plan from ZBoard"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "failed to fetch maintenance plan from ZBoard"
        cleanup_handoff_request "$op_id"
        return 1
    fi

    plan_kind="$(kv_get "$stage/plan.env" KIND)"
    [ -n "$plan_kind" ] && kind="$plan_kind"
    action="$(kv_get "$stage/plan.env" ACTION)"
    version="$(kv_get "$stage/plan.env" DESIRED_VERSION)"
    desired_sha="$(kv_get "$stage/plan.env" DESIRED_SHA256)"
    artifact_url="$(kv_get "$stage/plan.env" ARTIFACT_URL)"
    rollback_target="$(kv_get "$stage/plan.env" ROLLBACK_TARGET_OPERATION_ID)"
    runtime_b64="$(kv_get "$stage/plan.env" RUNTIME_CONFIG_B64)"
    runtime_compat_b64="$(kv_get "$stage/plan.env" RUNTIME_CONFIG_COMPAT_B64)"
    manage_b64="$(kv_get "$stage/plan.env" MANAGE_SCRIPT_B64)"

    if [ -n "$manage_b64" ]; then
        decode_b64_to_file "$manage_b64" "$stage/zero-node-manage.sh" 0755 || true
    fi

    if [ "$action" = "rollback" ]; then
        target_id="${rollback_target:-latest}"
        write_maintenance_status "$op_id" "$kind" "running" "rolling back to backup $target_id"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "rolling back to backup $target_id"
        acquire_lock_file "$PUB_LOCK" 9 20 || {
            rm -rf "$stage"
            write_maintenance_status "$op_id" "$kind" "rollback_failed" "" "failed to acquire publication lock"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rollback_failed" "" "failed to acquire publication lock"
            cleanup_handoff_request "$op_id"
            return 1
        }
        if rollback_generation_unlocked "$target_id"; then
            release_lock_file "$PUB_LOCK"
            rm -rf "$stage"
            write_maintenance_status "$op_id" "$kind" "succeeded" "rolled back to backup $target_id"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "succeeded" "rolled back to backup $target_id"
            cleanup_handoff_request "$op_id"
            log "rollback to $target_id succeeded"
            return 0
        fi
        release_lock_file "$PUB_LOCK"
        rm -rf "$stage"
        write_maintenance_status "$op_id" "$kind" "rollback_failed" "" "failed to restore backup $target_id"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rollback_failed" "" "failed to restore backup $target_id"
        cleanup_handoff_request "$op_id"
        return 1
    fi

    if [ -z "$artifact_url" ] || [ -z "$desired_sha" ] || [ -z "$runtime_b64" ]; then
        rm -rf "$stage"
        write_maintenance_status "$op_id" "$kind" "failed" "" "maintenance plan missing artifact or runtime config" "$version"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "maintenance plan missing artifact or runtime config"
        cleanup_handoff_request "$op_id"
        return 1
    fi

    if ! decode_b64_to_file "$runtime_b64" "$stage/runtime.json" 0600; then
        rm -rf "$stage"
        write_maintenance_status "$op_id" "$kind" "failed" "" "invalid runtime config encoding" "$version"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "invalid runtime config encoding"
        cleanup_handoff_request "$op_id"
        return 1
    fi
    if [ -n "$runtime_compat_b64" ]; then
        decode_b64_to_file "$runtime_compat_b64" "$stage/runtime.compat.json" 0600 || true
    fi

    write_maintenance_status "$op_id" "$kind" "running" "downloading Zero $version" "" "$version"
    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "downloading Zero $version"

    if ! http_get_to_file "$artifact_url" "$stage/zero" "Bearer $ZERO_PANEL_API_KEY" "$ZBOARD_SOURCE_ID"; then
        rm -rf "$stage"
        write_maintenance_status "$op_id" "$kind" "failed" "" "failed to download Zero $version binary" "$version"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "failed to download Zero $version binary"
        cleanup_handoff_request "$op_id"
        return 1
    fi

    write_maintenance_status "$op_id" "$kind" "running" "activating and verifying Zero $version" "" "$version"
    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "activating and verifying Zero $version"

    rc=0
    activate_staged_generation "$stage" "$op_id" "$desired_sha" "$panel_url" "$ZBOARD_SOURCE_ID" "$VERIFY_TIMEOUT" || rc=$?
    rm -rf "$stage"
    case "$rc" in
        0)
            write_maintenance_status "$op_id" "$kind" "succeeded" "Zero $version activated and healthy" "" "$version"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "succeeded" "Zero $version activated and healthy"
            cleanup_handoff_request "$op_id"
            log "operation $op_id succeeded (Zero $version)"
            return 0
            ;;
        2)
            write_maintenance_status "$op_id" "$kind" "rolled_back" "Zero $version failed health check; previous generation restored" "new binary failed health check" "$version"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rolled_back" "Zero $version failed health check; previous generation restored" "new binary failed health check"
            cleanup_handoff_request "$op_id"
            warn "operation $op_id rolled back cleanly"
            return 1
            ;;
        3)
            write_maintenance_status "$op_id" "$kind" "rollback_failed" "" "Zero $version activation failed and automatic rollback failed" "$version"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rollback_failed" "" "Zero $version activation failed and automatic rollback failed"
            cleanup_handoff_request "$op_id"
            warn "operation $op_id rollback failed"
            return 1
            ;;
        *)
            write_maintenance_status "$op_id" "$kind" "failed" "" "preflight or config validation failed; current Zero unchanged" "$version"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "preflight or config validation failed; current Zero unchanged"
            cleanup_handoff_request "$op_id"
            warn "operation $op_id failed before switching runtime"
            return 1
            ;;
    esac
}

cmd_maintain() {
    require_root
    install -d -m 0755 "$VAR_DIR" "$MAINT_DIR" "$MAINT_REQ_DIR" "$MAINT_STATUS_DIR"
    acquire_lock_file "$MAINT_LOCK" 8 60 || fail "failed to acquire maintenance lock $MAINT_LOCK"
    trap 'release_lock_file "$MAINT_LOCK"' EXIT
    cmd_maintain_unlocked "$@"
}

cmd_process_handoff() {
    require_root
    install -d -m 0755 "$VAR_DIR" "$MAINT_DIR" "$MAINT_REQ_DIR" "$MAINT_STATUS_DIR"
    acquire_lock_file "$MAINT_LOCK" 8 60 || fail "failed to acquire maintenance lock $MAINT_LOCK"
    trap 'release_lock_file "$MAINT_LOCK"' EXIT

    cph_failed=0
    for cph_req in "$MAINT_REQ_DIR"/*.json; do
        [ -f "$cph_req" ] || continue
        cph_base="${cph_req##*/}"
        cph_id="${cph_base%.json}"
        case "$cph_id" in
            ''|0|0*|*[!0-9]*)
                warn "ignoring non-canonical maintenance request file $cph_base"
                continue
                ;;
        esac
        cph_kind=$(sed -n 's/.*"kind"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$cph_req" | head -n 1)
        [ -n "$cph_kind" ] || cph_kind="kernel_update"
        if ! cmd_maintain_unlocked "$cph_id" "$cph_kind"; then
            cph_failed=1
        fi
    done
    return "$cph_failed"
}

cmd_status() {
    op_id="${1:-}"
    if [ -n "$op_id" ] && [ -r "$MAINT_STATUS_DIR/$op_id.json" ]; then
        cat "$MAINT_STATUS_DIR/$op_id.json"
    elif [ -r "$MAINT_STATUS_DIR/latest.json" ]; then
        cat "$MAINT_STATUS_DIR/latest.json"
    else
        printf '{"state":"unknown"}\n'
    fi
}

usage() {
    cat <<'EOF'
Usage: zboard-zero-manage <command> [options]

Commands:
  install         [--panel-url URL --node-id ID --bootstrap-token TOKEN]
                  [--stage-dir DIR --operation-id ID --expected-sha SHA [--panel-url URL] [--source-id ID] [--enable-bbr]]
  process-handoff Process pending Zero maintenance handoff requests
  maintain        <operation_id> [kind]
  rollback        <operation_id|latest>
  apply-bbr
  status          [operation_id]
EOF
}

cmd="${1:-}"
[ -n "$cmd" ] || { usage >&2; exit 2; }
shift

case "$cmd" in
    install)         cmd_install "$@" ;;
    process-handoff) cmd_process_handoff "$@" ;;
    maintain)        cmd_maintain "$@" ;;
    rollback)        cmd_rollback "$@" ;;
    apply-bbr)       apply_bbr_sysctl ;;
    status)          cmd_status "$@" ;;
    -h|--help|help)  usage ;;
    *) fail "unknown command: $cmd" ;;
esac
