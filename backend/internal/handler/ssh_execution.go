package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	sshadapter "github.com/zerodenet/zboard/backend/internal/adapters/ssh"
	"github.com/zerodenet/zboard/backend/internal/capabilities/network"
	"github.com/zerodenet/zboard/backend/internal/model"
	"golang.org/x/crypto/ssh"
)

func (h *handlers) execSSHCommand(node model.Node, command string) (string, time.Duration, error) {
	return h.execSSHCommandWithPrivilege(node, command, false)
}

func (h *handlers) execSSHCommandWithPrivilege(node model.Node, command string, privileged bool) (string, time.Duration, error) {
	return h.execSSHCommandWithPrivilegeContext(context.Background(), node, command, privileged)
}

func (h *handlers) execSSHCommandWithPrivilegeContext(ctx context.Context, node model.Node, command string, privileged bool) (string, time.Duration, error) {
	start := time.Now()
	if lease := sharedNodeSSHFromContext(ctx, node.ID); lease != nil {
		borrowed, err := lease.borrow(ctx, node, func(dialCtx context.Context) (*sshadapter.RemoteSession, error) {
			conn, _, err := h.dialNodeSSHContext(dialCtx, node)
			if err != nil {
				return nil, err
			}
			return h.newSSHRemoteSession(conn, node), nil
		})
		if err != nil {
			return "", time.Since(start), err
		}
		stop := context.AfterFunc(ctx, borrowed.invalidate)
		defer stop()
		out, err := borrowed.Run(command, privileged)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return out, time.Since(start), err
	}
	conn, _, err := h.dialNodeSSHContext(ctx, node)
	if err != nil {
		return "", time.Since(start), err
	}
	remote := h.newSSHRemoteSession(conn, node)
	defer remote.Close()
	stop := context.AfterFunc(ctx, func() { _ = remote.Close() })
	defer stop()
	out, err := remote.Run(command, privileged)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return out, time.Since(start), err
}

func (h *handlers) newSSHRemoteSession(client *ssh.Client, node model.Node) *sshadapter.RemoteSession {
	return sshadapter.NewRemoteSession(client, func(command string, privileged bool) (string, string, bool, error) {
		return h.prepareSSHCommand(node, command, privileged)
	})
}

func (h *handlers) dialNodeSSH(node model.Node) (*ssh.Client, time.Duration, error) {
	return h.dialNodeSSHContext(context.Background(), node)
}

func (h *handlers) dialNodeSSHContext(ctx context.Context, node model.Node) (*ssh.Client, time.Duration, error) {
	if err := h.checkSSHCleanupFence(ctx, node); err != nil {
		return nil, 0, err
	}
	result, err := h.dialNodeSSHTransport(ctx, node)
	if err != nil {
		return nil, result.Elapsed, err
	}
	if err := h.pinSSHHostKeyContext(ctx, node.ID, node.SSHHostKeyFingerprint, result.ObservedHostFingerprint); err != nil {
		_ = result.Client.Close()
		return nil, result.Elapsed, err
	}
	return result.Client, result.Elapsed, nil
}

func (h *handlers) checkSSHCleanupFence(ctx context.Context, node model.Node) error {
	pending, err := h.services.JobResourceFence.Pending(ctx, network.NodeCleanupResource(node.SSHHost, node.SSHPort, node.SSHJumpID()))
	if err != nil {
		return fmt.Errorf("check node cleanup fence: %w", err)
	}
	if pending {
		return errors.New("该 SSH 主机仍有未完成的节点清理任务；请先完成、复核或取消清理，再执行节点运维")
	}
	return nil
}

// Cleanup uses the same transport and host-key checks but must not pin a new
// key or be fenced by its own cleanup job.
func (h *handlers) dialNodeSSHTransport(ctx context.Context, node model.Node) (sshadapter.DialResult, error) {
	request, err := h.nodeSSHRequest(node)
	if err != nil {
		return sshadapter.DialResult{}, err
	}
	if jumpID := node.SSHJumpID(); jumpID != 0 {
		if jumpID == node.ID {
			return sshadapter.DialResult{}, errors.New("不能将当前节点设为自己的 SSH 跳板")
		}
		jump, err := h.loadNodeContext(ctx, jumpID)
		if err != nil {
			return sshadapter.DialResult{}, fmt.Errorf("读取 SSH 跳板 #%d 失败: %w", jumpID, err)
		}
		if !jump.CanJumpSSH() {
			return sshadapter.DialResult{}, fmt.Errorf("SSH 跳板 #%d 必须处于正常或维护状态、使用直连并完成 SSH 验证", jumpID)
		}
		if err := h.checkSSHCleanupFence(ctx, jump); err != nil {
			return sshadapter.DialResult{}, fmt.Errorf("SSH 跳板 #%d: %w", jumpID, err)
		}
		jumpRequest, err := h.nodeSSHRequest(jump)
		if err != nil {
			return sshadapter.DialResult{}, fmt.Errorf("读取 SSH 跳板 #%d 凭据失败: %w", jumpID, err)
		}
		request.Jump = &jumpRequest
	}
	return sshadapter.Dial(ctx, request)
}

func (h *handlers) nodeSSHRequest(node model.Node) (sshadapter.DialRequest, error) {
	credential, err := h.credentialCipher.Decrypt(node.SSHPwd)
	if err != nil {
		return sshadapter.DialRequest{}, fmt.Errorf("decrypt node ssh credential: %w", err)
	}
	method := normalizeSSHAuthMethod(node.SSHAuthMethod)
	passphrase := ""
	if method == sshAuthPrivateKey {
		passphrase, err = h.credentialCipher.Decrypt(node.SSHPrivateKeyPassphrase)
		if err != nil {
			return sshadapter.DialRequest{}, fmt.Errorf("decrypt node ssh private key passphrase: %w", err)
		}
	}
	return sshadapter.DialRequest{
		Host: node.SSHHost, Port: node.SSHPort, User: node.SSHUser, AuthMethod: method, Credential: credential,
		PrivateKeyPassphrase: passphrase, ExpectedHostFingerprint: node.SSHHostKeyFingerprint,
	}, nil
}

func (h *handlers) pinSSHHostKey(nodeID uint, expectedFingerprint string, observedFingerprint string) error {
	return h.pinSSHHostKeyContext(context.Background(), nodeID, expectedFingerprint, observedFingerprint)
}

func (h *handlers) pinSSHHostKeyContext(ctx context.Context, nodeID uint, expectedFingerprint string, observedFingerprint string) error {
	expected := strings.TrimSpace(expectedFingerprint)
	observed := strings.TrimSpace(observedFingerprint)
	if err := sshadapter.ValidateHostKeyFingerprint(observed); err != nil {
		return fmt.Errorf("record SSH host key: %w", err)
	}
	return h.services.SSHHostTrust.Pin(ctx, nodeID, expected, observed)
}
