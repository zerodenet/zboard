package network

import (
	"context"
	"errors"
	"time"
)

var ErrNodeTrafficNotSampled = errors.New("尚未收到节点流量采样。")

type NodeTrafficUsage struct {
	UsedBytes uint64     `json:"used_bytes"`
	SampledAt time.Time  `json:"sampled_at"`
	ResetAt   *time.Time `json:"reset_at,omitempty"`
}

type NodeTrafficResetter interface {
	Reset(context.Context, uint, uint) (NodeTrafficUsage, error)
}
