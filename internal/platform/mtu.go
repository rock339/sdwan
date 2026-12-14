package platform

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
