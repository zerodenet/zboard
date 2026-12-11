package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/hashicorp/go-hclog"
	hcplugin "github.com/hashicorp/go-plugin"
	pluginv1 "github.com/zerodenet/zboard/backend/pkg/pluginapi/v1"
	"google.golang.org/grpc"
)

type process struct {
	closeHost func()
	flushLogs func()
	client    *hcplugin.Client
	api       pluginv1.PluginControlClient
	directory string
}

func startProcess(ctx context.Context, root string, p *Package, logs *pluginLogBuffer, environment ...string) (*process, error) {
	rel := p.Manifest.Components.Server.Executables[runtime.GOOS+"-"+runtime.GOARCH]
	checksum, _ := hex.DecodeString(p.Manifest.Files[rel])
	directory, err := os.MkdirTemp(filepath.Join(root, "sockets"), "run-")
	if err != nil {
		return nil, err
	}
	binary := filepath.Join(directory, "plugin")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if err := os.WriteFile(binary, p.Files[rel], 0500); err != nil {
		os.RemoveAll(directory)
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(directory)
		}
	}()
	cmd := exec.Command(binary)
	cmd.Dir = directory
	cmd.Env = append([]string{}, environment...)
	logger := hclog.NewNullLogger()
	var syncStdout io.Writer = io.Discard
	var syncStderr io.Writer = io.Discard
	var flushLogs func()
	if logs != nil {
		stdoutWriter := newPluginLogWriter(logs, "stdout")
		stderrWriter := newPluginLogWriter(logs, "stderr")
		hostWriter := newPluginLogWriter(logs, "host")
		syncStdout = stdoutWriter
		syncStderr = stderrWriter
		logger = hclog.New(&hclog.LoggerOptions{
			Name:        p.Manifest.ID,
			Output:      hostWriter,
			Level:       hclog.Warn,
			DisableTime: true,
		})
		flushLogs = func() {
			stdoutWriter.Flush()
			stderrWriter.Flush()
			hostWriter.Flush()
		}
	}
	client := hcplugin.NewClient(&hcplugin.ClientConfig{
		HandshakeConfig: pluginv1.Handshake, Plugins: pluginv1.ClientMap(), Cmd: cmd,
		AllowedProtocols: []hcplugin.Protocol{hcplugin.ProtocolGRPC}, AutoMTLS: true, SkipHostEnv: true,
		SecureConfig: &hcplugin.SecureConfig{Checksum: checksum, Hash: sha256.New()}, StartTimeout: 10 * time.Second,
		Logger: logger, SyncStdout: syncStdout, SyncStderr: syncStderr,
		UnixSocketConfig: &hcplugin.UnixSocketConfig{TempDir: filepath.Join(root, "sockets")},
		GRPCDialOptions:  []grpc.DialOption{grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(pluginv1.MaxControlMessageBytes), grpc.MaxCallSendMsgSize(pluginv1.MaxControlMessageBytes))},
	})
	rpc, err := client.Client()
	if err != nil {
		client.Kill()
		if flushLogs != nil {
			flushLogs()
		}
		if detail := logs.recentDiagnostic(); detail != "" {
			return nil, fmt.Errorf("plugin process failed to start: %s", detail)
		}
		return nil, errors.New("plugin process failed to start")
	}
	raw, err := rpc.Dispense("control")
	if err != nil {
		client.Kill()
		if flushLogs != nil {
			flushLogs()
		}
		return nil, errors.New("plugin protocol negotiation failed")
	}
	proc := &process{flushLogs: flushLogs, client: client, api: raw.(pluginv1.PluginControlClient), directory: directory}
	info, err := proc.api.GetInfo(ctx, &pluginv1.Empty{})
	if err != nil || info.Id != p.Manifest.ID || info.Version != p.Manifest.Version || info.Protocol != 1 || len(info.Capabilities) != len(p.Manifest.Capabilities) {
		proc.close()
		return nil, errors.New("plugin identity does not match signed manifest")
	}
	for _, c := range info.Capabilities {
		if !slices.Contains(p.Manifest.Capabilities, c) {
			proc.close()
			return nil, errors.New("runtime requests unsupported capability")
		}
	}
	health, err := proc.api.Health(ctx, &pluginv1.Empty{})
	if err != nil || !health.Healthy {
		detail := ""
		if health != nil {
			detail = sanitizePluginRPCDetail(err, health.Message)
		} else {
			detail = sanitizePluginRPCDetail(err, "")
		}
		proc.close()
		if detail != "" {
			return nil, fmt.Errorf("plugin health check failed: %s", detail)
		}
		return nil, errors.New("plugin health check failed")
	}
	if logs != nil {
		logs.append("host", fmt.Sprintf("plugin process started (version %s)", p.Manifest.Version))
	}
	ok = true
	return proc, nil
}
func (p *process) close() {
	if p != nil {
		if p.closeHost != nil {
			p.closeHost()
		}
		p.client.Kill()
		if p.flushLogs != nil {
			p.flushLogs()
		}
		os.RemoveAll(p.directory)
	}
}
func (p *process) apply(ctx context.Context, raw []byte, rev uint64, previous ...[]byte) ([]byte, error) {
	request := &pluginv1.ConfigRequest{ConfigJson: raw, Revision: rev}
	if len(previous) > 0 {
		request.PreviousConfigJson = previous[0]
	}
	normalized, err := p.api.ValidateConfig(ctx, request)
	if err != nil || normalized == nil || validConfig(normalized.NormalizedJson) != nil {
		if detail := sanitizePluginRPCDetail(err, ""); detail != "" {
			return nil, fmt.Errorf("plugin rejected configuration: %s", detail)
		}
		return nil, errors.New("plugin rejected configuration")
	}
	res, err := p.api.ApplyConfig(ctx, &pluginv1.ConfigRequest{ConfigJson: normalized.NormalizedJson, Revision: rev})
	if err != nil || res == nil || !res.Healthy {
		msg := ""
		if res != nil {
			msg = res.Message
		}
		if detail := sanitizePluginRPCDetail(err, msg); detail != "" {
			return nil, fmt.Errorf("plugin could not apply configuration: %s", detail)
		}
		return nil, errors.New("plugin could not apply configuration")
	}
	return normalized.NormalizedJson, nil
}
