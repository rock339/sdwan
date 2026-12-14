// Package acl 执行控制面编译后的过滤器，出方向与入方向各执行一次。
package acl

import "sdwan/internal/proto"

// Direction 是过滤方向。
type Direction uint8

const (
	Ingress Direction = iota
	Egress
)

// Stats 是过滤器计数。
type Stats struct {
	Allowed uint64
	Denied  uint64
}

// Engine 是规则执行引擎；默认拒绝。
type Engine interface {
	Update(rules []proto.FilterRule, version uint64) error
	Allow(dir Direction, pkt []byte) bool
	Stats() Stats
}

// NewEngine 构造过滤引擎。
func NewEngine() Engine { panic("not implemented") }
