package path

import (
	"time"

	"sdwan/internal/proto"
)

// 路径基础分（终稿 §4.3）。
const (
	scoreDirectV6   = 100
	scoreDirectV4   = 80
	scorePeerRelay  = 50
	scoreHomeRelay  = 30
	scoreOtherRelay = 10
)

// HomeScope 标记"归属中继"。契约里 Path 没有区域字段，
// 暂用 Endpoint.Scope 承载该标记；T3.4 接入中继表后可换成显式字段。
const HomeScope = "home"

// 评分修正项上限。
const (
	maxRTTPenalty  = 20
	maxLossPenalty = 100
)

// BaseScore 返回路径基础分：v6 直连 100、v4 直连 80、对等中继 50、
// 归属中继 30、其他区域中继 10。
func BaseScore(kind Kind, family proto.Family) int {
	switch kind {
	case KindDirect:
		if family == proto.FamilyV6 {
			return scoreDirectV6
		}
		return scoreDirectV4
	case KindPeerRelay:
		return scorePeerRelay
	case KindRegionRelay:
		return scoreOtherRelay
	}
	return 0
}

// EffectiveScore 在基础分上扣除 RTT 与丢包惩罚：
//   - 每 10ms 扣 1 分，最多扣 20 分；
//   - 丢包率每 1% 扣 1 分，最多扣 100 分。
//
// 区域中继若带 HomeScope 标记，基础分按归属中继 30 计。
func EffectiveScore(p Path) int {
	base := BaseScore(p.Kind, p.Endpoint.Family)
	if p.Kind == KindRegionRelay && p.Endpoint.Scope == HomeScope {
		base = scoreHomeRelay
	}

	score := base
	if p.RTT > 0 {
		penalty := int(p.RTT / (10 * time.Millisecond))
		if penalty > maxRTTPenalty {
			penalty = maxRTTPenalty
		}
		score -= penalty
	}
	if p.Loss > 0 {
		penalty := int(p.Loss * 100)
		if penalty > maxLossPenalty {
			penalty = maxLossPenalty
		}
		score -= penalty
	}
	score -= classPenalty(p.Endpoint.Class)

	if score < 0 {
		score = 0
	}
	return score
}

type selector struct{}

// NewSelector 构造选路器：只挑状态可用（VALID/ACTIVE/DEGRADED）且评分最高的路径。
func NewSelector() Selector { return selector{} }

// Select 返回评分最高的可用路径；同分时优先 RTT 低、再优先直连。
func (selector) Select(paths []Path) (Path, bool) {
	var best Path
	found := false

	for _, p := range paths {
		if !usable(p.State) {
			continue
		}
		if !found {
			best, found = p, true
			continue
		}
		if better(p, best) {
			best = p
		}
	}
	return best, found
}

func usable(s State) bool {
	switch s {
	case StateValid, StateActive, StateDegraded:
		return true
	}
	return false
}

// better 比较两条路径：先评分，再 RTT，最后直连优先。
func better(a, b Path) bool {
	as, bs := EffectiveScore(a), EffectiveScore(b)
	if as != bs {
		return as > bs
	}
	if a.RTT != b.RTT {
		return a.RTT < b.RTT
	}
	return a.Kind < b.Kind
}
