package path

import (
	"strconv"

	"sdwan/internal/proto"
)

// ClassifyNAT 用探测观测到的源地址推断 NAT/防火墙类型。
//
// 口径（终稿 §4.8）：
//   - IPv6：以能否收到 PONG 为准，收到即 OPEN，否则 BLOCKED；
//   - IPv4：同一对端多次探测的映射地址保持不变为 EIM，端口漂移为 APDM。
//
// ADM 需要多个目标地址才能区分，留待多 STUN/多对端样本（T3.6 完整版）。
func ClassifyNAT(family proto.Family, observed []proto.Endpoint) proto.NATClass {
	if len(observed) == 0 {
		return proto.NATBlocked
	}
	if family == proto.FamilyV6 {
		return proto.NATOpen
	}

	seen := make(map[string]struct{}, len(observed))
	for _, o := range observed {
		seen[o.Addr.String()+":"+strconv.Itoa(int(o.Port))] = struct{}{}
	}
	if len(seen) <= 1 {
		return proto.NATEIM
	}
	return proto.NATAPDM
}

// classPenalty 把 NAT 分类折算成分数惩罚：对称 NAT 与不可达降权。
func classPenalty(c proto.NATClass) int {
	switch c {
	case proto.NATAPDM:
		return 10
	case proto.NATADM, proto.NATStateful:
		return 5
	case proto.NATBlocked:
		return 20
	}
	return 0
}
