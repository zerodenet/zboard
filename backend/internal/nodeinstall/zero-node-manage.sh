#!/bin/sh
# Unified Zero node installer, reverse-control maintenance executor, and rollback utility.
# Managed by ZBoard. Designed to be readable, auditable, modifiable, and standalone-usable.
#
# Subcommands:
#   install   [--panel-url URL --node-id ID --bootstrap-token TOKEN]
#             [--stage-dir DIR --operation-id ID --expected-sha SHA [--panel-url URL] [--source-id ID] [--enable-bbr]]
#   maintain  <operation_id> [kind]
#   rollback  <operation_id|latest>
#   apply-bbr
#   status    [operation_id]
#
# Environment overrides (mainly for isolated testing):
#   ZERO_MANAGE_ROOT         Root filesystem prefix (default: empty / real root)
#   ZERO_SYSTEMCTL_BIN       systemctl executable (default: systemctl)
#   ZERO_CONTROL_SOCKET      Zero control socket path (default: /run/zerodenet/control.sock)
#   ZERO_CURL_INSECURE       Set to 1 to pass -k to curl (self-signed dev/intranet TLS)
#   ZERO_SKIP_ROOT_CHECK     Set to 1 in unprivileged container test harness only
set -eu

ROOT="${ZERO_MANAGE_ROOT:-}"
SYSTEMCTL="${ZERO_SYSTEMCTL_BIN:-systemctl}"
CONTROL_SOCKET="${ZERO_CONTROL_SOCKET:-$ROOT/run/zerodenet/control.sock}"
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
PUB_LOCK="$VAR_DIR/config-publication.lock"
MAINT_LOCK="$VAR_DIR/maintenance.lock"
EVENT_OUTBOX="$VAR_DIR/event-outbox.jsonl"
EVENT_OWNER_FILE="$VAR_DIR/zboard-event-state.owner"
UNIT_DIR="$ROOT/etc/systemd/system"
ZERO_UNIT="$UNIT_DIR/zero.service"
MAINT_UNIT="$UNIT_DIR/zboard-zero-maintenance@.service"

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
    [ "$(uname -s)" = "Linux" ] || fail "unsupported OS: $(uname -s) (Linux required)"
    arch="$(uname -m 2>/dev/null || printf unknown)"
    [ "$arch" = "x86_64" ] || fail "unsupported architecture: $arch (x86_64 required)"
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

utc_now() {
    date -u '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || printf ''
}

write_maintenance_status() {
    op_id="$1"
    kind="$2"
    status="$3"
    msg="${4:-}"
    err_msg="${5:-}"
    install -d -m 0755 "$MAINT_DIR"
    ts="$(utc_now)"
    payload=$(printf '{"operation_id":"%s","kind":"%s","status":"%s","message":"%s","error":"%s","updated_at":"%s"}\n' \
        "$(json_escape "$op_id")" \
        "$(json_escape "$kind")" \
        "$(json_escape "$status")" \
        "$(json_escape "$msg")" \
        "$(json_escape "$err_msg")" \
        "$(json_escape "$ts")")
    tmp="$MAINT_DIR/.status.json.tmp.$$"
    printf '%s' "$payload" > "$tmp"
    chmod 0644 "$tmp"
    mv -f "$tmp" "$MAINT_DIR/$op_id.json"
    cp -f "$MAINT_DIR/$op_id.json" "$tmp"
    mv -f "$tmp" "$MAINT_DIR/status.json"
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
    panel_url="$1"
    source_id="$2"
    install -d -m 0755 "$ETC_DIR"
    tmp="$ETC_DIR/.panel.env.tmp.$$"
    printf 'ZBOARD_PANEL_URL=%s\nZBOARD_SOURCE_ID=%s\n' "$panel_url" "$source_id" > "$tmp"
    chmod 0600 "$tmp"
    mv -f "$tmp" "$PANEL_ENV"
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

    cat > "$MAINT_UNIT.tmp.$$" <<'EOF'
[Unit]
Description=ZBoard Zero maintenance task %i
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=root
ExecStart=/usr/local/sbin/zboard-zero-manage maintain %i kernel_update
EOF
    chmod 0644 "$MAINT_UNIT.tmp.$$"
    mv -f "$MAINT_UNIT.tmp.$$" "$MAINT_UNIT"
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
    backup="$1"
    if [ -L "$CURRENT_LINK" ]; then
        printf 'symlink\n' > "$backup/old_config_kind"
        readlink "$CURRENT_LINK" > "$backup/old_link"
    elif [ -f "$CURRENT_LINK" ]; then
        printf 'file\n' > "$backup/old_config_kind"
        cp -a "$CURRENT_LINK" "$backup/current.json"
        printf '\n' > "$backup/old_link"
    else
        printf 'missing\n' > "$backup/old_config_kind"
        printf '\n' > "$backup/old_link"
    fi
}

restore_current_configuration() {
    backup="$1"
    kind="symlink"
    if [ -f "$backup/old_config_kind" ]; then
        kind="$(cat "$backup/old_config_kind")"
    fi
    case "$kind" in
        symlink)
            old_target="$(cat "$backup/old_link" 2>/dev/null || true)"
            if [ -n "$old_target" ]; then
                ln -sfn "$old_target" "$CURRENT_LINK.rollback"
                mv -Tf "$CURRENT_LINK.rollback" "$CURRENT_LINK"
            else
                rm -f "$CURRENT_LINK"
            fi
            ;;
        file)
            cp -a "$backup/current.json" "$CURRENT_LINK.rollback"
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
    expected_sha="${1:-}"
    timeout_secs="${2:-30}"
    if [ -n "$expected_sha" ]; then
        cur_sha="$(sha256sum "$BIN_PATH" 2>/dev/null | awk '{print $1}')"
        [ "$cur_sha" = "$expected_sha" ] || return 1
    fi
    elapsed=0
    while [ "$elapsed" -lt "$timeout_secs" ]; do
        if "$SYSTEMCTL" is-active --quiet zero >/dev/null 2>&1; then
            if "$BIN_PATH" status --json --socket "$CONTROL_SOCKET" >/dev/null 2>&1; then
                return 0
            fi
        fi
        sleep 1
        elapsed=$((elapsed + 1))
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
    stage="$1"
    op_id="$2"
    expected_sha="$3"
    panel_url="${4:-}"
    source_id="${5:-}"
    verify_timeout="${6:-30}"

    generation="$GEN_DIR/$op_id.json"
    backup="$BACKUP_ROOT/$op_id"

    actual_sha="$(sha256sum "$stage/zero" | awk '{print $1}')"
    [ "$actual_sha" = "$expected_sha" ] || fail "binary SHA-256 mismatch (got $actual_sha, expected $expected_sha)"
    chmod 0755 "$stage/zero"

    if [ -r "$stage/zero.env" ]; then
        set -a
        # shellcheck disable=SC1090
        . "$stage/zero.env"
        set +a
    elif [ -r "$ZERO_ENV" ]; then
        set -a
        # shellcheck disable=SC1090
        . "$ZERO_ENV"
        set +a
    fi

    "$stage/zero" build_info >/dev/null
    if ! "$stage/zero" validate "$stage/runtime.json" >/dev/null; then
        printf 'ZBOARD_CONFIG_VALIDATION_REJECTED_CURRENT_UNCHANGED\n' >&2
        return 1
    fi

    install -d -m 0755 "$ROOT/usr/local/bin" "$GEN_DIR" "$BACKUP_ROOT" "$MAINT_DIR" "$ROOT/usr/local/sbin"
    exec 9>"$PUB_LOCK"
    flock -w 20 9

    install -d -m 0700 "$backup"
    had_bin=0; had_env=0; had_service=0; old_active=0; old_enabled=0
    backup_current_configuration "$backup"
    if [ -f "$BIN_PATH" ]; then cp -a "$BIN_PATH" "$backup/zero"; had_bin=1; fi
    if [ -f "$ZERO_ENV" ]; then cp -a "$ZERO_ENV" "$backup/zero.env"; had_env=1; fi
    if [ -f "$ZERO_UNIT" ]; then cp -a "$ZERO_UNIT" "$backup/zero.service"; had_service=1; fi
    if "$SYSTEMCTL" is-active --quiet zero >/dev/null 2>&1; then old_active=1; fi
    if "$SYSTEMCTL" is-enabled --quiet zero >/dev/null 2>&1; then old_enabled=1; fi
    printf '%s\n' "$had_bin" > "$backup/had_bin"
    printf '%s\n' "$had_env" > "$backup/had_env"
    printf '%s\n' "$had_service" > "$backup/had_service"
    printf '%s\n' "$old_active" > "$backup/old_active"
    printf '%s\n' "$old_enabled" > "$backup/old_enabled"

    # Optional event-state owner marker (preserve on same panel+source, isolate on foreign owner)
    if [ -n "$panel_url" ] && [ -n "$source_id" ]; then
        owner_hash="$(printf '["%s/api/zero/events","%s"]' "${panel_url%/}" "$source_id" | sha256sum | awk '{print $1}')"
        if [ -f "$EVENT_OWNER_FILE" ] && [ "$(cat "$EVENT_OWNER_FILE")" != "$owner_hash" ]; then
            cp -p "$EVENT_OWNER_FILE" "$backup/event-state.owner"
            if [ -f "$EVENT_OUTBOX" ]; then
                "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
                mv "$EVENT_OUTBOX" "$backup/event-state.outbox"
            fi
        fi
        printf '%s\n' "$owner_hash" > "$EVENT_OWNER_FILE.next"
        chmod 0600 "$EVENT_OWNER_FILE.next"
        mv -f "$EVENT_OWNER_FILE.next" "$EVENT_OWNER_FILE"
    fi

    install -m 0755 "$stage/zero" "$BIN_PATH.next"
    mv -f "$BIN_PATH.next" "$BIN_PATH"
    install -m 0600 "$stage/runtime.json" "$generation"
    if [ -f "$stage/zero.env" ]; then
        install -m 0600 "$stage/zero.env" "$ZERO_ENV"
    fi
    if [ -f "$stage/zero.service" ]; then
        install -d -m 0755 "$UNIT_DIR"
        install -m 0644 "$stage/zero.service" "$ZERO_UNIT"
        if [ ! -f "$MAINT_UNIT" ]; then
            cat > "$MAINT_UNIT.tmp.$$" <<'EOF'
[Unit]
Description=ZBoard Zero maintenance task %i
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=root
ExecStart=/usr/local/sbin/zboard-zero-manage maintain %i kernel_update
EOF
            chmod 0644 "$MAINT_UNIT.tmp.$$"
            mv -f "$MAINT_UNIT.tmp.$$" "$MAINT_UNIT"
        fi
    else
        write_systemd_units
    fi
    if [ -n "$panel_url" ] && [ -n "$source_id" ]; then
        write_panel_env "$panel_url" "$source_id"
    fi
    if [ -f "$stage/cleanup-zero-node.sh" ]; then
        install -m 0755 "$stage/cleanup-zero-node.sh" "$CLEANUP_PATH"
    fi
    if [ -f "$stage/zero-node-manage.sh" ]; then
        install -m 0755 "$stage/zero-node-manage.sh" "$MANAGE_PATH.tmp.$$"
        mv -f "$MANAGE_PATH.tmp.$$" "$MANAGE_PATH"
    fi

    ln -sfn "$generation" "$CURRENT_LINK.next"
    mv -Tf "$CURRENT_LINK.next" "$CURRENT_LINK"

    "$SYSTEMCTL" daemon-reload
    "$SYSTEMCTL" enable zero >/dev/null 2>&1 || true
    if ! "$SYSTEMCTL" restart zero || ! verify_zero_healthy "$expected_sha" "$verify_timeout"; then
        warn "new Zero generation failed health verification; attempting automatic rollback"
        if rollback_generation_unlocked "$op_id"; then
            printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
            return 2
        fi
        printf 'ZBOARD_KERNEL_ROLLBACK_FAILED=1\n' >&2
        return 3
    fi

    printf '%s\n' "$op_id" > "$BACKUP_ROOT/latest"
    printf 'ZBOARD_KERNEL_ACTIVATED=1\n'
    return 0
}

rollback_generation_unlocked() {
    op_id="$1"
    if [ "$op_id" = "latest" ]; then
        [ -r "$BACKUP_ROOT/latest" ] || return 1
        op_id="$(cat "$BACKUP_ROOT/latest")"
    fi
    backup="$BACKUP_ROOT/$op_id"
    generation="$GEN_DIR/$op_id.json"
    [ -d "$backup" ] || return 1
    for key in had_bin had_env had_service old_active old_enabled old_link; do
        [ -f "$backup/$key" ] || return 1
    done
    had_bin="$(cat "$backup/had_bin")"
    had_env="$(cat "$backup/had_env")"
    had_service="$(cat "$backup/had_service")"
    old_active="$(cat "$backup/old_active")"
    old_enabled="$(cat "$backup/old_enabled")"
    case "$had_bin$had_env$had_service$old_active$old_enabled" in
        *[!01]*) return 1 ;;
    esac

    if [ "$had_bin" = "1" ]; then
        install -m 0755 "$backup/zero" "$BIN_PATH.rollback"
        mv -f "$BIN_PATH.rollback" "$BIN_PATH"
    else
        rm -f "$BIN_PATH"
    fi
    restore_current_configuration "$backup" || return 1
    if [ "$had_env" = "1" ]; then
        cp -a "$backup/zero.env" "$ZERO_ENV"
    else
        rm -f "$ZERO_ENV"
    fi
    if [ "$had_service" = "1" ]; then
        cp -a "$backup/zero.service" "$ZERO_UNIT"
    else
        rm -f "$ZERO_UNIT"
    fi
    if [ -f "$backup/event-state.outbox" ]; then
        "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
        mv "$backup/event-state.outbox" "$EVENT_OUTBOX"
    fi
    if [ -f "$backup/event-state.owner" ]; then
        cp -p "$backup/event-state.owner" "$EVENT_OWNER_FILE"
    fi
    rm -f "$generation"
    "$SYSTEMCTL" daemon-reload >/dev/null 2>&1 || true
    if [ "$old_enabled" = "1" ]; then
        "$SYSTEMCTL" enable zero >/dev/null 2>&1 || true
    else
        "$SYSTEMCTL" disable zero >/dev/null 2>&1 || true
    fi
    if [ "$old_active" = "1" ]; then
        "$SYSTEMCTL" restart zero || return 1
        verify_zero_healthy "" 30 || return 1
    else
        "$SYSTEMCTL" stop zero >/dev/null 2>&1 || true
    fi
    return 0
}

cmd_rollback() {
    require_root
    op_id="${1:-latest}"
    install -d -m 0755 "$VAR_DIR"
    exec 9>"$PUB_LOCK"
    flock -w 20 9
    rollback_generation_unlocked "$op_id" || fail "rollback for operation $op_id failed"
    printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
}

report_operation_status() {
    panel_url="$1"
    source_id="$2"
    api_key="$3"
    op_id="$4"
    status="$5"
    message="${6:-}"
    err_msg="${7:-}"

    installed_ver=""
    installed_sha=""
    config_sha=""
    if [ -x "$BIN_PATH" ]; then
        installed_ver=$("$BIN_PATH" build_info 2>/dev/null | awk -F': ' '$1=="build_id"{print $2; exit}' || true)
        installed_sha=$(sha256sum "$BIN_PATH" 2>/dev/null | awk '{print $1}' || true)
    fi
    if [ -f "$CURRENT_LINK" ]; then
        config_sha=$(sha256sum "$CURRENT_LINK" 2>/dev/null | awk '{print $1}' || true)
    fi
    report_body=$(printf 'status=%s\nmessage=%s\nerror=%s\nplatform_os=%s\narchitecture=%s\nlibc=%s\ninstalled_version=%s\ninstalled_sha256=%s\napplied_config_sha256=%s\n' \
        "$status" \
        "$(printf '%s' "$message" | tr '\n\r' '  ')" \
        "$(printf '%s' "$err_msg" | tr '\n\r' '  ')" \
        "$(detect_os)" \
        "$(detect_arch)" \
        "$(detect_libc)" \
        "$installed_ver" \
        "$installed_sha" \
        "$config_sha")
    tmp_out="$(mktemp)"
    http_post_kv "${panel_url%/}/api/zero/maintenance/operations/$op_id/report" "$report_body" "$tmp_out" "Bearer $api_key" "$source_id" >/dev/null 2>&1 || true
    rm -f "$tmp_out"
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
        activate_staged_generation "$stage_dir" "$operation_id" "$expected_sha" "$panel_url" "$source_id" 30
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
    cleanup_b64="$(kv_get "$stage/bundle.env" CLEANUP_SCRIPT_B64)"
    manage_b64="$(kv_get "$stage/bundle.env" MANAGE_SCRIPT_B64)"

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

    write_maintenance_status "$op_id" "kernel_update" "running" "downloading Zero $version"
    report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "running" "downloading Zero $version"

    log "downloading Zero $version ($artifact_sha)..."
    http_get_to_file "$artifact_url" "$stage/zero" "Bearer $connector_key" "$source_id" \
        || {
            write_maintenance_status "$op_id" "kernel_update" "failed" "" "failed to download Zero artifact"
            report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "failed" "" "failed to download Zero artifact"
            fail "failed to download Zero artifact"
        }

    log "installing and activating Zero $version..."
    rc=0
    activate_staged_generation "$stage" "$op_id" "$artifact_sha" "$panel_url" "$source_id" 30 || rc=$?
    if [ "$rc" = "0" ]; then
        if [ "$enable_bbr" = "1" ]; then
            apply_bbr_sysctl || true
        fi
        write_maintenance_status "$op_id" "kernel_update" "succeeded" "Zero $version installed and healthy"
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "succeeded" "Zero $version installed and healthy"
        log "Zero $version is running and connected to $panel_url (source_id=$source_id)"
        return 0
    elif [ "$rc" = "2" ]; then
        write_maintenance_status "$op_id" "kernel_update" "rolled_back" "health check failed; previous generation restored" "new Zero failed health check"
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "rolled_back" "health check failed; previous generation restored" "new Zero failed health check"
        fail "Zero $version failed health check; previous generation was restored"
    elif [ "$rc" = "3" ]; then
        write_maintenance_status "$op_id" "kernel_update" "rollback_failed" "" "activation failed and rollback did not restore healthy Zero"
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "rollback_failed" "" "activation failed and rollback did not restore healthy Zero"
        fail "Zero $version activation failed and automatic rollback failed"
    else
        write_maintenance_status "$op_id" "kernel_update" "failed" "" "validation or preflight failed before switching runtime"
        report_operation_status "$panel_url" "$source_id" "$connector_key" "$op_id" "failed" "" "validation or preflight failed before switching runtime"
        fail "Zero $version preflight/validation failed; current runtime untouched"
    fi
}

cmd_maintain() {
    require_root
    op_id="${1:-}"
    kind="${2:-kernel_update}"
    case "$op_id" in
        ''|*[!0-9]*) fail "operation_id must be a canonical positive decimal integer" ;;
    esac

    install -d -m 0755 "$VAR_DIR" "$MAINT_DIR"
    exec 8>"$MAINT_LOCK"
    flock -w 60 8

    # Idempotency guard: if this exact operation_id already finished, re-report and exit 0.
    if [ -r "$MAINT_DIR/$op_id.json" ]; then
        prev_status=$(sed -n 's/.*"status":"\([^"]*\)".*/\1/p' "$MAINT_DIR/$op_id.json" | head -n 1)
        case "$prev_status" in
            succeeded|rolled_back|failed|rollback_failed)
                log "operation $op_id already reached terminal state ($prev_status); skipping duplicate execution"
                if [ -r "$PANEL_ENV" ] && [ -r "$ZERO_ENV" ]; then
                    read_panel_env
                    read_connector_key
                    report_operation_status "$ZBOARD_PANEL_URL" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "$prev_status" "idempotent replay of terminal state"
                fi
                return 0
                ;;
        esac
    fi

    read_panel_env
    read_connector_key
    panel_url="${ZBOARD_PANEL_URL%/}"

    write_maintenance_status "$op_id" "$kind" "running" "fetching maintenance plan"
    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "fetching maintenance plan"

    stage="$(mktemp -d "${TMPDIR:-/tmp}/zboard-zero-maint.XXXXXX")"
    trap 'rm -rf "$stage"' EXIT

    if ! http_get_to_file "$panel_url/api/zero/maintenance/operations/$op_id/plan?format=env" "$stage/plan.env" "Bearer $ZERO_PANEL_API_KEY" "$ZBOARD_SOURCE_ID"; then
        write_maintenance_status "$op_id" "$kind" "failed" "" "failed to fetch maintenance plan from ZBoard"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "failed to fetch maintenance plan from ZBoard"
        fail "failed to fetch maintenance plan for operation $op_id"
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
        write_maintenance_status "$op_id" "$kind" "running" "rolling back to backup $target_id"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "rolling back to backup $target_id"
        exec 9>"$PUB_LOCK"
        flock -w 20 9
        if rollback_generation_unlocked "$target_id"; then
            write_maintenance_status "$op_id" "$kind" "succeeded" "rolled back to backup $target_id"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "succeeded" "rolled back to backup $target_id"
            log "rollback to $target_id succeeded"
            return 0
        fi
        write_maintenance_status "$op_id" "$kind" "rollback_failed" "" "failed to restore backup $target_id"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rollback_failed" "" "failed to restore backup $target_id"
        fail "rollback to $target_id failed"
    fi

    [ -n "$artifact_url" ] && [ -n "$desired_sha" ] && [ -n "$runtime_b64" ] || {
        write_maintenance_status "$op_id" "$kind" "failed" "" "maintenance plan missing artifact or runtime config"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "maintenance plan missing artifact or runtime config"
        fail "incomplete maintenance plan"
    }

    decode_b64_to_file "$runtime_b64" "$stage/runtime.json" 0600 || {
        write_maintenance_status "$op_id" "$kind" "failed" "" "invalid runtime config encoding"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "invalid runtime config encoding"
        fail "invalid runtime config encoding"
    }

    write_maintenance_status "$op_id" "$kind" "running" "downloading Zero $version"
    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "downloading Zero $version"

    if ! http_get_to_file "$artifact_url" "$stage/zero" "Bearer $ZERO_PANEL_API_KEY" "$ZBOARD_SOURCE_ID"; then
        write_maintenance_status "$op_id" "$kind" "failed" "" "failed to download Zero $version binary"
        report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "failed to download Zero $version binary"
        fail "failed to download artifact"
    fi

    write_maintenance_status "$op_id" "$kind" "running" "activating and verifying Zero $version"
    report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "running" "activating and verifying Zero $version"

    rc=0
    activate_staged_generation "$stage" "$op_id" "$desired_sha" "$panel_url" "$ZBOARD_SOURCE_ID" 30 || rc=$?
    case "$rc" in
        0)
            write_maintenance_status "$op_id" "$kind" "succeeded" "Zero $version activated and healthy"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "succeeded" "Zero $version activated and healthy"
            log "operation $op_id succeeded (Zero $version)"
            ;;
        2)
            write_maintenance_status "$op_id" "$kind" "rolled_back" "Zero $version failed health check; previous generation restored" "new binary failed health check"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rolled_back" "Zero $version failed health check; previous generation restored" "new binary failed health check"
            warn "operation $op_id rolled back cleanly"
            return 1
            ;;
        3)
            write_maintenance_status "$op_id" "$kind" "rollback_failed" "" "Zero $version activation failed and automatic rollback failed"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "rollback_failed" "" "Zero $version activation failed and automatic rollback failed"
            fail "operation $op_id rollback failed"
            ;;
        *)
            write_maintenance_status "$op_id" "$kind" "failed" "" "preflight or config validation failed; current Zero unchanged"
            report_operation_status "$panel_url" "$ZBOARD_SOURCE_ID" "$ZERO_PANEL_API_KEY" "$op_id" "failed" "" "preflight or config validation failed; current Zero unchanged"
            fail "operation $op_id failed before switching runtime"
            ;;
    esac
}

cmd_status() {
    op_id="${1:-}"
    if [ -n "$op_id" ] && [ -r "$MAINT_DIR/$op_id.json" ]; then
        cat "$MAINT_DIR/$op_id.json"
    elif [ -r "$MAINT_DIR/status.json" ]; then
        cat "$MAINT_DIR/status.json"
    else
        printf '{"status":"unknown"}\n'
    fi
}

usage() {
    cat <<'EOF'
Usage: zboard-zero-manage <command> [options]

Commands:
  install   [--panel-url URL --node-id ID --bootstrap-token TOKEN]
            [--stage-dir DIR --operation-id ID --expected-sha SHA [--panel-url URL] [--source-id ID] [--enable-bbr]]
  maintain  <operation_id> [kind]
  rollback  <operation_id|latest>
  apply-bbr
  status    [operation_id]
EOF
}

cmd="${1:-}"
[ -n "$cmd" ] || { usage >&2; exit 2; }
shift

case "$cmd" in
    install)   cmd_install "$@" ;;
    maintain)  cmd_maintain "$@" ;;
    rollback)  cmd_rollback "$@" ;;
    apply-bbr) apply_bbr_sysctl ;;
    status)    cmd_status "$@" ;;
    -h|--help|help) usage ;;
    *) fail "unknown command: $cmd" ;;
esac
