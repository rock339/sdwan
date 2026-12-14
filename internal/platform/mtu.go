package platform

import "sdwan/internal/proto"

// MTU 档位与固定开销（终稿 §1.4、§5.5）。
const (
	// OuterOverhead 是隧道外层开销：24B 头 + 16B AEAD 标签。
	OuterOverhead = 24 + 16
	// OptimumMTU 是默认内层 MTU，对应外层 1280，覆盖 IPv6 最小路径 MTU。
	OptimumMTU = 1240
	// MaxInnerMTU 是已知 1500 链路下的内层上限。
	MaxInnerMTU = 1400
	// MinPathMTU 是 IPv6 要求的最小链路 MTU。
	MinPathMTU = 1280
)

const (
	ipv4HeaderLen = 20
	ipv6HeaderLen = 40
	tcpHeaderLen  = 20
)

// OuterMTU 返回承载给定内层 MTU 所需的外层 MTU。
func OuterMTU(inner int) int {
	return inner + OuterOverhead
}

// MSS 返回该内层 MTU 下应钳制的 TCP MSS：
// IPv4 为 MTU-40，IPv6 为 MTU-60，避免内层分片。
func MSS(inner int, family proto.Family) int {
	switch family {
	case proto.FamilyV6:
		return clampPositive(inner - ipv6HeaderLen - tcpHeaderLen)
	default:
		return clampPositive(inner - ipv4HeaderLen - tcpHeaderLen)
	}
}

func clampPositive(v int) int {
	if v < 0 {
		return 0
	}
	return v
}
