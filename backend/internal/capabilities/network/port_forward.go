package network

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const portForwardTagPrefix = "port-forward-"

func PortForwardTag(id uint) string { return portForwardTagPrefix + strconv.FormatUint(uint64(id), 10) }

func ParsePortForwardTag(tag string) (uint, bool) {
	value, ok := strings.CutPrefix(tag, portForwardTagPrefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseUint(value, 10, strconv.IntSize)
	return uint(id), err == nil && id != 0 && tag == PortForwardTag(uint(id))
}

type PortForwardMapping struct {
	Port          int    `json:"port"`
	TargetAddress string `json:"target_address"`
	TargetPort    int    `json:"target_port"`
}

type PortForwardBatch struct {
	NodeID        uint                 `json:"node_id"`
	ListenAddress string               `json:"listen_address"`
	Mappings      []PortForwardMapping `json:"mappings"`
}

type PortForwardUpdate struct {
	ListenAddress string `json:"listen_address"`
	PortForwardMapping
}

var ErrPortForwardMissing = errors.New("port forward not found")

func (b *PortForwardBatch) Normalize() error {
	if b.NodeID == 0 || len(b.Mappings) == 0 || len(b.Mappings) > 100 {
		return &NetworkEntryMutationValidation{Message: "请选择监听节点，并填写 1–100 条映射。"}
	}
	addr, err := NormalizeProtocolListenAddress(b.ListenAddress)
	if err != nil {
		return &NetworkEntryMutationValidation{Message: "请输入有效的本地监听地址。"}
	}
	b.ListenAddress = addr
	ports := make(map[int]bool, len(b.Mappings))
	for i, row := range b.Mappings {
		row.TargetAddress = strings.TrimSpace(row.TargetAddress)
		if ports[row.Port] || !networkEntryAddressValid(row.TargetAddress) || row.Port < 1 || row.Port > 65535 || row.TargetPort < 1 || row.TargetPort > 65535 {
			return &NetworkEntryMutationValidation{Message: fmt.Sprintf("第 %d 行地址或端口无效，或监听端口重复。", i+1)}
		}
		ports[row.Port] = true
		b.Mappings[i] = row
	}
	return nil
}

type PortForwardSample struct {
	NodeID, ForwardID  uint
	CoreID, FlowID     string
	BytesUp, BytesDown int64
	At                 time.Time
}
