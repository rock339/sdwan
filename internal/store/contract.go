// Package store 是持久化层：只认自己的模型与 proto 标识，不依赖 control 与 netmap。
package store

import (
	"context"

	"sdwan/internal/proto"
)

// Network 是一个虚拟网络的持久化记录。
type Network struct {
	ID     uint32
	Name   string
	DHCPv4 string
	DHCPv6 string
}

// Device 是一个成员设备的持久化记录。
type Device struct {
	ID     uint64
	NetID  uint32
	Key    proto.NodeKey
	VMAC   [16]byte
	Addr4  string
	Addr6  string
	Online bool
}

// Route 是一条子网路由记录。
type Route struct {
	NetID    uint32
	Dst      string
	Via      string
	Priority int
}

// Store 是存储契约；一个 DSN 只允许一个写进程。
type Store interface {
	Network(ctx context.Context, id uint32) (Network, error)
	DeviceByKey(ctx context.Context, netID uint32, key proto.NodeKey) (Device, error)
	UpsertDevice(ctx context.Context, d Device) error
	Routes(ctx context.Context, netID uint32) ([]Route, error)
	Close() error
}

// Open 按 DSN 打开存储；后端实现见 T2.5。
func Open(dsn string) (Store, error) { panic("not implemented") }
