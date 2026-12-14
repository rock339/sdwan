// Package policy 把策略文档编译为每节点的过滤器规则，只依赖 proto。
package policy

import "sdwan/internal/proto"

// Compile 把策略源编译为规则集，并返回对应版本号。
func Compile(src []byte) ([]proto.FilterRule, uint64, error) { panic("not implemented") }
