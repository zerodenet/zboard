package model

import "strings"

func (n Node) SSHJumpID() uint {
	if n.SSHJumpNodeID == nil {
		return 0
	}
	return *n.SSHJumpNodeID
}

func (n Node) CanJumpSSH() bool {
	return (n.LifecycleStatus == "active" || n.LifecycleStatus == "maintenance") &&
		n.SSHJumpID() == 0 && n.SSHVerifiedAt != nil &&
		strings.TrimSpace(n.SSHHostKeyFingerprint) != "" &&
		strings.TrimSpace(n.SSHHost) != "" && strings.TrimSpace(n.SSHUser) != "" && n.SSHPwd != "" &&
		n.SSHPort > 0 && n.SSHPort <= 65535
}
