package zero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zerodenet/zboard/backend/internal/nodecleanup"
	"github.com/zerodenet/zboard/backend/internal/nodeinstall"
)

const kernelSystemdUnit = `[Unit]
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
`

var kernelSHA256Pattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type KernelRemoteSession interface {
	Run(command string, privileged bool) (string, error)
	RunWithLifetime(context.Context, string, bool) (string, error)
	Upload(path, mode string, payload []byte) error
	Close() error
}

type KernelRemoteDialer interface {
	Dial(context.Context) (KernelRemoteSession, error)
}

type KernelInstallRequest struct {
	OperationID     uint
	Binary          []byte
	BinarySHA256    string
	RuntimeConfig   []byte
	ConnectorKey    string
	UseSCP          bool
	ExpectedVersion string
	// Only an already observed node may adopt queues from an older installation
	// that predates the event-state ownership marker.
	PreserveLegacyEventState bool
}

type KernelInstaller struct {
	Dialer     KernelRemoteDialer
	NewStageID func() string
}

func (i KernelInstaller) Install(parent context.Context, request KernelInstallRequest) error {
	if i.Dialer == nil || request.OperationID == 0 || len(request.Binary) == 0 || len(request.RuntimeConfig) == 0 || !kernelSHA256Pattern.MatchString(request.BinarySHA256) || request.ConnectorKey == "" {
		return errors.New("invalid staged Zero binary, configuration, or connector credential")
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()
	session, err := i.Dialer.Dial(ctx)
	if err != nil {
		return err
	}
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	stageID := uuid.NewString()
	if i.NewStageID != nil {
		stageID = i.NewStageID()
	}
	if strings.TrimSpace(stageID) == "" {
		return errors.New("empty Zero staging identity")
	}
	stage := "/tmp/zboard-zero-" + stageID
	if output, err := session.Run("install -d -m 0700 "+shellQuote(stage), false); err != nil {
		return operationError(ctx, fmt.Errorf("create Zero staging directory: %w: %s", err, output))
	}
	if request.UseSCP {
		// Best-effort cleanup also covers transfer or build_id failures before activation.
		defer session.Run("rm -rf "+shellQuote(stage), false)
	}
	files := []struct {
		path string
		mode string
		data []byte
	}{
		{stage + "/zero", "0700", request.Binary},
		{stage + "/runtime.json", "0600", request.RuntimeConfig},
		{stage + "/zero.env", "0600", []byte("ZERO_PANEL_API_KEY=" + request.ConnectorKey + "\n")},
		{stage + "/cleanup-zero-node.sh", "0700", nodecleanup.Script},
		{stage + "/zboard-zero-manage.sh", "0700", nodeinstall.Script},
	}
	if panelEnv := renderKernelPanelEnv(request.RuntimeConfig); len(panelEnv) > 0 {
		files = append(files, struct {
			path string
			mode string
			data []byte
		}{stage + "/panel.env", "0600", panelEnv})
	}
	for _, file := range files {
		upload := session.Upload
		if request.UseSCP {
			scp, ok := session.(interface {
				UploadSCP(string, string, []byte) error
			})
			if !ok {
				return errors.New("remote session does not support required SCP transfer")
			}
			upload = scp.UploadSCP
		}
		if err := upload(file.path, file.mode, file.data); err != nil {
			return operationError(ctx, fmt.Errorf("stage %s: %w", file.path, err))
		}
	}
	var capabilities NativeBuildInfo
	{
		output, err := session.Run("test \"$(sha256sum "+shellQuote(stage+"/zero")+" | awk '{print $1}')\" = "+shellQuote(request.BinarySHA256)+" && "+shellQuote(stage+"/zero")+" build_info", false)
		if err != nil {
			return operationError(ctx, fmt.Errorf("inspect uploaded kernel: %w", err))
		}
		info, infoErr := ParseNativeBuildInfo(output, request.RuntimeConfig)
		if infoErr != nil {
			return infoErr
		}
		capabilities = info
		if info.FeaturesDeclared && !info.Features["status-api"] {
			return fmt.Errorf("%w：本次托管安装需要控制接口，未替换当前内核", ErrConfigurationCapabilityUnavailable)
		}
		if request.ExpectedVersion != "" && info.Version != request.ExpectedVersion {
			return fmt.Errorf("uploaded kernel version %q does not match requested %q", info.Version, request.ExpectedVersion)
		}
	}
	preserveEventState, err := prepareKernelEventState(session, stage, request)
	if err != nil {
		return operationError(ctx, err)
	}
	if preserveEventState && (capabilities.Features["connector"] || !capabilities.FeaturesDeclared) {
		if output, err := session.Run(shellQuote(stage+"/zero")+" connector state --json "+shellQuote(stage+"/runtime.json"), true); err != nil {
			return operationError(ctx, fmt.Errorf("Zero persistent-state preflight failed; kernel left unchanged: %w: %s", err, truncateOutput(output)))
		}
	}
	output, err := session.Run(BuildUnifiedKernelInstallCommand(stage, request.BinarySHA256, request.OperationID), true)
	if err != nil {
		if configurationConfirmedUnapplied(output) && unsupportedConfigurationCapability(output) {
			return fmt.Errorf("%w：%s", ErrConfigurationCapabilityUnavailable, truncateOutput(output))
		}
		return operationError(ctx, fmt.Errorf("activate Zero (automatic rollback attempted): %w: %s", err, truncateOutput(output)))
	}
	return operationError(ctx, nil)
}

func (i KernelInstaller) Rollback(parent context.Context, operationID uint) error {
	if i.Dialer == nil || operationID == 0 {
		return errors.New("invalid Zero rollback request")
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	session, err := i.Dialer.Dial(ctx)
	if err != nil {
		return fmt.Errorf("connect for Zero rollback: %w", err)
	}
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	output, err := session.Run(BuildUnifiedKernelRollbackCommand(operationID), true)
	if err != nil {
		return operationError(ctx, fmt.Errorf("rollback Zero generation: %w: %s", err, truncateOutput(output)))
	}
	return operationError(ctx, nil)
}

func operationError(ctx context.Context, operationErr error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return operationErr
}

func truncateOutput(value string) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > 2000 {
		return string(runes[:2000]) + "…"
	}
	return value
}

// BuildUnifiedKernelInstallCommand invokes the single unified
// `zboard-zero-manage.sh install --stage-dir ...` entrypoint so SSH installs
// and one-line bootstrap installs share the exact same atomic install/rollback
// implementation without drifting.
func BuildUnifiedKernelInstallCommand(stage, binarySHA string, operationID uint) string {
	return fmt.Sprintf(`set -eu
stage=%s
trap 'rm -rf "$stage"' EXIT
sh "$stage/zboard-zero-manage.sh" install --stage-dir "$stage" --operation-id %s --expected-sha %s --self-script "$stage/zboard-zero-manage.sh"
`, shellQuote(stage), shellQuote(fmt.Sprintf("%d", operationID)), shellQuote(binarySHA))
}

// BuildUnifiedKernelRollbackCommand delegates rollback to the installed
// unified `/usr/local/sbin/zboard-zero-manage rollback <op_id>` binary,
// falling back to the legacy inline script only on pre-unified nodes.
func BuildUnifiedKernelRollbackCommand(operationID uint) string {
	return fmt.Sprintf(`set -eu
if [ -x /usr/local/sbin/zboard-zero-manage ]; then
  exec /usr/local/sbin/zboard-zero-manage rollback %s
fi
%s`, shellQuote(fmt.Sprintf("%d", operationID)), BuildKernelRollbackScript(operationID))
}

func BuildKernelInstallScript(stage, binarySHA string, operationID uint) string {
	generation := fmt.Sprintf("/etc/zerodenet/generations/%d.json", operationID)
	backup := fmt.Sprintf("/var/lib/zerodenet/backups/%d", operationID)
	return fmt.Sprintf(`set -eu
stage=%s
generation=%s
backup=%s
expected_sha=%s
test "$(id -u)" = "0"
test "$(uname -s)" = "Linux"
test "$(uname -m)" = "x86_64"
command -v systemctl >/dev/null
command -v flock >/dev/null
actual_sha="$(sha256sum "$stage/zero" | awk '{print $1}')"
test "$actual_sha" = "$expected_sha"
set -a
. "$stage/zero.env"
set +a
"$stage/zero" build_info >/dev/null
runtime_src="$stage/runtime.json"
if ! val_out=$("$stage/zero" validate "$runtime_src" 2>&1); then
  if [ -r "$stage/runtime.compat.json" ] && printf '%%s\n' "$val_out" | grep -qi 'maintenance'; then
    runtime_src="$stage/runtime.compat.json"
    if ! "$stage/zero" validate "$runtime_src" >/dev/null; then
      printf 'ZBOARD_CONFIG_VALIDATION_REJECTED_CURRENT_UNCHANGED\n' >&2
      exit 1
    fi
  else
    printf '%%s\n' "$val_out" >&2
    printf 'ZBOARD_CONFIG_VALIDATION_REJECTED_CURRENT_UNCHANGED\n' >&2
    exit 1
  fi
fi
install -d -m 0755 /usr/local/bin /etc/zerodenet/generations /var/lib/zerodenet/backups
exec 9>/var/lib/zerodenet/config-publication.lock
flock -w 20 9
install -d -m 0700 "$backup"
%s
validate_event_state_plan
had_bin=0; had_env=0; had_service=0; old_active=0; old_enabled=0
backup_current_configuration
if [ -f /usr/local/bin/zero ]; then cp -a /usr/local/bin/zero "$backup/zero"; had_bin=1; fi
if [ -f /etc/zerodenet/zero.env ]; then cp -a /etc/zerodenet/zero.env "$backup/zero.env"; had_env=1; fi
if [ -f /etc/systemd/system/zero.service ]; then cp -a /etc/systemd/system/zero.service "$backup/zero.service"; had_service=1; fi
if systemctl is-active --quiet zero >/dev/null 2>&1; then old_active=1; fi
if systemctl is-enabled --quiet zero >/dev/null 2>&1; then old_enabled=1; fi
printf '%%s\n' "$had_bin" > "$backup/had_bin"
printf '%%s\n' "$had_env" > "$backup/had_env"
printf '%%s\n' "$had_service" > "$backup/had_service"
printf '%%s\n' "$old_active" > "$backup/old_active"
printf '%%s\n' "$old_enabled" > "$backup/old_enabled"
rollback() {
  if [ "${event_state_touched:-0}" = 1 ]; then restore_event_state || return 1; fi
  if [ "$had_bin" = "1" ]; then
    install -m 0755 "$backup/zero" /usr/local/bin/zero.rollback
    mv -f /usr/local/bin/zero.rollback /usr/local/bin/zero
  else
    rm -f /usr/local/bin/zero
  fi
  restore_current_configuration || return 1
  if [ "$had_env" = "1" ]; then cp -a "$backup/zero.env" /etc/zerodenet/zero.env; else rm -f /etc/zerodenet/zero.env; fi
  if [ "$had_service" = "1" ]; then cp -a "$backup/zero.service" /etc/systemd/system/zero.service; else rm -f /etc/systemd/system/zero.service; fi
  systemctl daemon-reload >/dev/null 2>&1 || true
  if [ "$old_enabled" = "1" ]; then systemctl enable zero >/dev/null 2>&1 || true; else systemctl disable zero >/dev/null 2>&1 || true; fi
  if [ "$old_active" = "1" ]; then systemctl restart zero >/dev/null 2>&1 || true; else systemctl stop zero >/dev/null 2>&1 || true; fi
}
trap 'rc=$?; if [ "$rc" != "0" ]; then rollback; fi; exit "$rc"' EXIT
prepare_event_state
install -m 0755 "$stage/zero" /usr/local/bin/zero.next
mv -f /usr/local/bin/zero.next /usr/local/bin/zero
install -m 0600 "$runtime_src" "$generation"
install -m 0600 "$stage/zero.env" /etc/zerodenet/zero.env
install -m 0644 "$stage/zero.service" /etc/systemd/system/zero.service
if [ -f "$stage/zboard-zero-maintenance.path" ]; then install -m 0644 "$stage/zboard-zero-maintenance.path" /etc/systemd/system/zboard-zero-maintenance.path; fi
if [ -f "$stage/zboard-zero-maintenance.service" ]; then install -m 0644 "$stage/zboard-zero-maintenance.service" /etc/systemd/system/zboard-zero-maintenance.service; fi
rm -f /etc/systemd/system/zboard-zero-maintenance@.service
if [ -f "$stage/panel.env" ]; then install -m 0600 "$stage/panel.env" /etc/zerodenet/panel.env; fi
ln -sfn "$generation" /etc/zerodenet/current.json.next
mv -Tf /etc/zerodenet/current.json.next /etc/zerodenet/current.json
install -d -m 0755 /usr/local/sbin /var/lib/zerodenet/maintenance /var/lib/zerodenet/maintenance/requests /var/lib/zerodenet/maintenance/status
install -m 0755 "$stage/cleanup-zero-node.sh" /usr/local/sbin/zboard-zero-cleanup
if [ -f "$stage/zboard-zero-manage.sh" ]; then install -m 0755 "$stage/zboard-zero-manage.sh" /usr/local/sbin/zboard-zero-manage; fi
systemctl daemon-reload
systemctl enable zero >/dev/null
systemctl enable --now zboard-zero-maintenance.path >/dev/null 2>&1 || systemctl enable zboard-zero-maintenance.path >/dev/null 2>&1 || true
systemctl restart zero
printf '%%s\n' %s > /var/lib/zerodenet/backups/latest
trap - EXIT
rm -rf "$stage"
printf 'ZBOARD_KERNEL_ACTIVATED=1\n'
`, shellQuote(stage), shellQuote(generation), shellQuote(backup), shellQuote(binarySHA), kernelEventStateShell+kernelConfigurationShell, shellQuote(fmt.Sprintf("%d", operationID)))
}

func renderKernelPanelEnv(rawConfig []byte) []byte {
	var doc struct {
		API struct {
			EventSinks []struct {
				Tag      string `json:"tag"`
				URL      string `json:"url"`
				SourceID string `json:"source_id"`
			} `json:"event_sinks"`
		} `json:"api"`
	}
	if json.Unmarshal(rawConfig, &doc) != nil {
		return nil
	}
	for _, sink := range doc.API.EventSinks {
		if sink.Tag == "zboard" && strings.TrimSpace(sink.URL) != "" && strings.TrimSpace(sink.SourceID) != "" {
			panelURL := strings.TrimSuffix(strings.TrimSpace(sink.URL), "/api/zero/events")
			panelURL = strings.TrimRight(panelURL, "/")
			if panelURL != "" {
				return []byte(fmt.Sprintf("ZBOARD_PANEL_URL=%s\nZBOARD_SOURCE_ID=%s\n", panelURL, strings.TrimSpace(sink.SourceID)))
			}
		}
	}
	return nil
}

func BuildKernelRollbackScript(operationID uint) string {
	generation := fmt.Sprintf("/etc/zerodenet/generations/%d.json", operationID)
	backup := fmt.Sprintf("/var/lib/zerodenet/backups/%d", operationID)
	return fmt.Sprintf(`set -eu
backup=%s
generation=%s
test "$(id -u)" = "0"
test -d "$backup"
exec 9>/var/lib/zerodenet/config-publication.lock
flock -w 20 9
%s
for key in had_bin had_env had_service old_active old_enabled old_link; do test -f "$backup/$key"; done
had_bin="$(cat "$backup/had_bin")"
had_env="$(cat "$backup/had_env")"
had_service="$(cat "$backup/had_service")"
old_active="$(cat "$backup/old_active")"
old_enabled="$(cat "$backup/old_enabled")"
case "$had_bin$had_env$had_service$old_active$old_enabled" in *[!01]*) exit 1;; esac
validate_configuration_backup
restore_event_state
if [ "$had_bin" = "1" ]; then
  install -m 0755 "$backup/zero" /usr/local/bin/zero.rollback
  mv -f /usr/local/bin/zero.rollback /usr/local/bin/zero
else
  rm -f /usr/local/bin/zero
fi
restore_current_configuration
if [ "$had_env" = "1" ]; then cp -a "$backup/zero.env" /etc/zerodenet/zero.env; else rm -f /etc/zerodenet/zero.env; fi
if [ "$had_service" = "1" ]; then cp -a "$backup/zero.service" /etc/systemd/system/zero.service; else rm -f /etc/systemd/system/zero.service; fi
rm -f "$generation"
systemctl daemon-reload
if [ "$old_enabled" = "1" ]; then systemctl enable zero >/dev/null; else systemctl disable zero >/dev/null 2>&1 || true; fi
if [ "$old_active" = "1" ]; then systemctl restart zero; else systemctl stop zero >/dev/null 2>&1 || true; fi
printf 'ZBOARD_KERNEL_ROLLED_BACK=1\n'
`, shellQuote(backup), shellQuote(generation), kernelEventStateShell+kernelConfigurationShell)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
