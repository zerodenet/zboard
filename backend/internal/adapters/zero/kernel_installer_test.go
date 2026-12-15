package zero

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type kernelRemoteDialerStub struct {
	session *kernelRemoteSessionStub
	dials   int
	err     error
}

func (d *kernelRemoteDialerStub) Dial(ctx context.Context) (KernelRemoteSession, error) {
	d.dials++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.err != nil {
		return nil, d.err
	}
	return d.session, nil
}

type kernelRemoteSessionStub struct {
	runs           []kernelRemoteRun
	uploads        []kernelRemoteUpload
	closed         int
	buildInfo      string
	runErrorAt     int
	runErrorOutput string
	runOutputAt    map[int]string
	uploadErr      int
	eventStateMode string
}

const nativeTestBuildInfo = `build_id: 0.0.3-dev.202610102233
features: status-api,connector
protocol_capabilities: [{"protocol":"direct","compiled":true,"inbound":{"udp":{"supported":true}}},{"protocol":"vless","compiled":true},{"protocol":"socks5","compiled":true},{"protocol":"trojan","compiled":true},{"protocol":"vmess","compiled":true},{"protocol":"shadowsocks","compiled":true},{"protocol":"hysteria2","compiled":true},{"protocol":"mieru","compiled":true}]
`

type kernelRemoteRun struct {
	command    string
	privileged bool
}

func (s *kernelRemoteSessionStub) RunWithLifetime(ctx context.Context, command string, privileged bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.Run(command, privileged)
}

type kernelRemoteUpload struct {
	path string
	mode string
	data []byte
}

func (s *kernelRemoteSessionStub) Run(command string, privileged bool) (string, error) {
	s.runs = append(s.runs, kernelRemoteRun{command: command, privileged: privileged})
	if s.runErrorAt == len(s.runs) {
		if s.runErrorOutput != "" {
			return s.runErrorOutput, errors.New("run failed")
		}
		return "remote failure", errors.New("run failed")
	}
	if out, ok := s.runOutputAt[len(s.runs)]; ok {
		return out, nil
	}
	if strings.Contains(command, " build-info") || strings.Contains(command, " build_info") {
		if s.buildInfo != "" {
			return s.buildInfo, nil
		}
		return nativeTestBuildInfo, nil
	}
	if strings.HasSuffix(command, "\nevent_state_mode\n") {
		if s.eventStateMode != "" {
			return s.eventStateMode, nil
		}
		return "preserve", nil
	}
	if strings.Contains(command, "expected_sha=") {
		for _, line := range strings.Split(command, "\n") {
			if strings.HasPrefix(line, "expected_sha='") {
				return "ZBOARD_CONFIG_APPLIED=" + strings.TrimSuffix(strings.TrimPrefix(line, "expected_sha='"), "'"), nil
			}
		}
	}
	return "ok", nil
}

func (s *kernelRemoteSessionStub) Upload(path, mode string, payload []byte) error {
	s.uploads = append(s.uploads, kernelRemoteUpload{path: path, mode: mode, data: append([]byte(nil), payload...)})
	if s.uploadErr == len(s.uploads) {
		return errors.New("upload failed")
	}
	return nil
}

func (s *kernelRemoteSessionStub) Close() error {
	s.closed++
	return nil
}

func TestKernelInstallerStagesAndActivatesThroughRemotePort(t *testing.T) {
	session := &kernelRemoteSessionStub{}
	dialer := &kernelRemoteDialerStub{session: session}
	installer := KernelInstaller{Dialer: dialer, NewStageID: func() string { return "stage-id" }}
	err := installer.Install(context.Background(), KernelInstallRequest{
		OperationID: 41, Binary: []byte("binary"), BinarySHA256: strings.Repeat("a", 64),
		RuntimeConfig: []byte(`{"inbounds":[]}`), ConnectorKey: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if dialer.dials != 1 || len(session.runs) != 4 || len(session.uploads) != 8 || session.closed != 1 {
		t.Fatalf("dials=%d runs=%d uploads=%d closed=%d", dialer.dials, len(session.runs), len(session.uploads), session.closed)
	}
	if session.runs[0].privileged || !strings.Contains(session.runs[0].command, "/tmp/zboard-zero-stage-id") {
		t.Fatalf("staging command=%+v", session.runs[0])
	}
	if !session.runs[2].privileged || session.runs[2].command != "'/tmp/zboard-zero-stage-id/zero' connector state --json '/tmp/zboard-zero-stage-id/runtime.json'" {
		t.Fatalf("persistent-state preflight command=%+v", session.runs[2])
	}
	if !session.runs[3].privileged || !strings.Contains(session.runs[3].command, "ZBOARD_KERNEL_ACTIVATED") {
		t.Fatalf("activation command=%+v", session.runs[1])
	}
	want := []struct{ suffix, mode string }{
		{"/zero", "0700"},
		{"/runtime.json", "0600"},
		{"/zero.env", "0600"},
		{"/zero.service", "0644"},
		{"/cleanup-zero-node.sh", "0700"},
		{"/zboard-zero-manage.sh", "0700"},
		{"/zboard-zero-maintenance.path", "0644"},
		{"/zboard-zero-maintenance.service", "0644"},
	}
	for index, expected := range want {
		if !strings.HasSuffix(session.uploads[index].path, expected.suffix) || session.uploads[index].mode != expected.mode {
			t.Fatalf("upload[%d]=%+v", index, session.uploads[index])
		}
	}
}

func TestKernelInstallerDoesNotRequireUnusedConnectorOrVersionFloor(t *testing.T) {
	session := &kernelRemoteSessionStub{buildInfo: strings.Replace(strings.Replace(nativeTestBuildInfo, NativeBaselineVersion, "0.0.3-dev.202610100641", 1), "status-api,connector", "status-api", 1)}
	err := (KernelInstaller{Dialer: &kernelRemoteDialerStub{session: session}}).Install(context.Background(), KernelInstallRequest{OperationID: 9, Binary: []byte("binary"), BinarySHA256: strings.Repeat("a", 64), RuntimeConfig: []byte(`{"inbounds":[]}`), ConnectorKey: "secret", ExpectedVersion: "0.0.3-dev.202610100641"})
	if err != nil {
		t.Fatal(err)
	}
	activated := false
	for _, run := range session.runs {
		if strings.Contains(run.command, " connector ") || strings.Contains(run.command, "connector-state") {
			t.Fatal("unused connector capability required")
		}
		activated = activated || strings.Contains(run.command, "systemctl restart zero")
	}
	if !activated {
		t.Fatal("compatible operator-selected binary was not installed")
	}
}

func TestKernelInstallerLeavesRunningKernelUntouchedWhenPersistentStatePreflightFails(t *testing.T) {
	session := &kernelRemoteSessionStub{runErrorAt: 3, runErrorOutput: `{"compatible":false,"connector_files":[{"status":"incompatible"}]}`}
	err := (KernelInstaller{Dialer: &kernelRemoteDialerStub{session: session}, NewStageID: func() string { return "stage-id" }}).Install(context.Background(), KernelInstallRequest{
		OperationID: 41, Binary: []byte("binary"), BinarySHA256: strings.Repeat("a", 64), RuntimeConfig: []byte(`{"inbounds":[]}`), ConnectorKey: "secret",
	})
	if err == nil || !strings.Contains(err.Error(), "persistent-state preflight failed; kernel left unchanged") || !strings.Contains(err.Error(), `"compatible":false`) {
		t.Fatalf("preflight failure lost: %v", err)
	}
	if len(session.runs) != 3 || session.closed != 1 {
		t.Fatalf("runs=%+v closed=%d", session.runs, session.closed)
	}
	for _, run := range session.runs {
		if strings.Contains(run.command, "systemctl") || strings.Contains(run.command, "ZBOARD_KERNEL_ACTIVATED") || strings.Contains(run.command, "/usr/local/bin/zero") {
			t.Fatalf("preflight failure touched current runtime: %s", run.command)
		}
	}
}

func TestKernelInstallerStopsBeforeActivationWhenStagingFails(t *testing.T) {
	session := &kernelRemoteSessionStub{uploadErr: 2}
	installer := KernelInstaller{Dialer: &kernelRemoteDialerStub{session: session}, NewStageID: func() string { return "stage-id" }}
	err := installer.Install(context.Background(), KernelInstallRequest{
		OperationID: 41, Binary: []byte("binary"), BinarySHA256: strings.Repeat("a", 64), RuntimeConfig: []byte("{}"), ConnectorKey: "secret",
	})
	if err == nil || !strings.Contains(err.Error(), "runtime.json") || len(session.runs) != 1 {
		t.Fatalf("runs=%d err=%v", len(session.runs), err)
	}
}

func TestKernelInstallerPropagatesCancellationBeforeDial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dialer := &kernelRemoteDialerStub{session: &kernelRemoteSessionStub{}}
	err := (KernelInstaller{Dialer: dialer}).Install(ctx, KernelInstallRequest{
		OperationID: 41, Binary: []byte("binary"), BinarySHA256: strings.Repeat("a", 64), RuntimeConfig: []byte("{}"), ConnectorKey: "secret",
	})
	if !errors.Is(err, context.Canceled) || dialer.dials != 1 {
		t.Fatalf("dials=%d err=%v", dialer.dials, err)
	}
}

func TestKernelInstallerRollbackUsesPrivilegedRemoteSession(t *testing.T) {
	session := &kernelRemoteSessionStub{}
	installer := KernelInstaller{Dialer: &kernelRemoteDialerStub{session: session}}
	if err := installer.Rollback(context.Background(), 41); err != nil {
		t.Fatal(err)
	}
	if len(session.runs) != 1 || !session.runs[0].privileged || !strings.Contains(session.runs[0].command, "ZBOARD_KERNEL_ROLLED_BACK") || session.closed != 1 {
		t.Fatalf("runs=%+v closed=%d", session.runs, session.closed)
	}
}

func TestKernelInstallScriptsPersistAndConsumeRollbackMetadata(t *testing.T) {
	install := BuildKernelInstallScript("/tmp/stage", strings.Repeat("a", 64), 42)
	rollback := BuildKernelRollbackScript(42)
	for _, fragment := range []string{"$backup/old_active", "$backup/old_enabled", "systemctl disable zero"} {
		if !strings.Contains(install, fragment) || !strings.Contains(rollback, fragment) {
			t.Fatalf("install/rollback scripts are missing %q", fragment)
		}
	}
	if strings.Contains(rollback, `cp -a "$backup/zero" /usr/local/bin/zero`) {
		t.Fatal("rollback overwrites the running executable directly")
	}
}

type offlineKernelSession struct {
	kernelRemoteSessionStub
	scp     []kernelRemoteUpload
	version string
	scpErr  error
}

func (s *offlineKernelSession) UploadSCP(path, mode string, data []byte) error {
	s.scp = append(s.scp, kernelRemoteUpload{path: path, mode: mode, data: data})
	return s.scpErr
}
func (s *offlineKernelSession) Run(command string, privileged bool) (string, error) {
	output, err := s.kernelRemoteSessionStub.Run(command, privileged)
	if strings.HasSuffix(command, " build_info") {
		return strings.Replace(nativeTestBuildInfo, NativeBaselineVersion, s.version, 1), err
	}
	return output, err
}

type offlineKernelDialer struct{ session KernelRemoteSession }

func (d offlineKernelDialer) Dial(context.Context) (KernelRemoteSession, error) {
	return d.session, nil
}
func TestOfflineKernelInstallerUsesSCPAndChecksVersionBeforeActivation(t *testing.T) {
	for _, scenario := range []struct {
		name, version string
		scpErr        error
		activate      bool
	}{
		{"valid", NativeBaselineVersion, nil, true}, {"wrong version", "0.0.2", nil, false}, {"transfer rejected", NativeBaselineVersion, errors.New("denied"), false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := &offlineKernelSession{version: scenario.version, scpErr: scenario.scpErr}
			err := (KernelInstaller{Dialer: offlineKernelDialer{session: session}}).Install(context.Background(), KernelInstallRequest{OperationID: 12, Binary: []byte("binary"), BinarySHA256: strings.Repeat("a", 64), RuntimeConfig: []byte("{}"), ConnectorKey: "secret", UseSCP: true, ExpectedVersion: NativeBaselineVersion})
			activated := false
			for _, run := range session.runs {
				if strings.Contains(run.command, "ZBOARD_KERNEL_ACTIVATED") {
					activated = true
				}
			}
			if activated != scenario.activate || (err == nil) != scenario.activate || len(session.uploads) != 0 || len(session.scp) == 0 {
				t.Fatalf("activated=%v err=%v scp=%d stdin uploads=%d", activated, err, len(session.scp), len(session.uploads))
			}
			if !strings.HasPrefix(session.runs[len(session.runs)-1].command, "rm -rf ") {
				t.Fatal("offline staging was not cleaned")
			}
		})
	}
}
