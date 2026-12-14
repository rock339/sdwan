// Package path 负责候选、探测、评分与三条路径的状态机。
// 发送通过 Transport 接口完成，不直接依赖 tunnel，避免成环。
package path

import (
	"context"
	"time"

	"sdwan/internal/proto"
)

// Kind 是路径类型。
type Kind uint8

const (
	KindDirect Kind = iota
	KindPeerRelay
	KindRegionRelay
)

// State 是路径的统一状态。
type State uint8

const (
	StateIdle State = iota
	StateProbing
	StateValid
	StateActive
	StateDegraded
	StateFailed
)

// Candidate 是一个待探测的候选。
type Candidate struct {
	Peer     proto.NodeKey
	Endpoint proto.Endpoint
}

// Path 是一条路径的运行时视图。
type Path struct {
	Peer     proto.NodeKey
	Kind     Kind
	State    State
	Endpoint proto.Endpoint
	RTT      time.Duration
	Loss     float64
	Score    int
	Since    time.Time
}

// Result 是一次探测的结果。
type Result struct {
	OK       bool
	RTT      time.Duration
	Observed proto.Endpoint
}

// Prober 对单个候选发起探测。
type Prober interface {
	Probe(ctx context.Context, c Candidate) (Result, error)
}

// Transport 是路径层与隧道层之间的唯一桥。
type Transport interface {
	Send(ctx context.Context, peer proto.NodeKey, frame []byte) error
}

// Selector 依据评分选出一条路径。
type Selector interface {
	Select(paths []Path) (Path, bool)
}

// Event 记录一次路径切换。
type Event struct {
	Peer   proto.NodeKey
	From   Path
	To     Path
	Reason string
	At     time.Time
}

// Manager 维护对端的三条路径与事件流。
type Manager interface {
	UpdatePeer(ctx context.Context, p proto.Peer) error
	RemovePeer(peer proto.NodeKey) error
	Paths(peer proto.NodeKey) []Path
	Active(peer proto.NodeKey) (Path, bool)
	Subscribe() <-chan Event
	Run(ctx context.Context) error
}

// NewSelector 构造选路器。
func NewSelector() Selector { panic("not implemented") }

// NewManager 构造路径管理器。
func NewManager(p Prober, s Selector, t Transport) Manager { panic("not implemented") }
