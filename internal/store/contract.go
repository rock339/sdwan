// Package store 是持久化层：只认自己的模型与 proto 标识，不依赖 control 与 netmap。
package store

import (
	"context"
	"errors"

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
	ID    uint64
	NetID uint32
	Key   proto.NodeKey
	VMAC  [16]byte
	// MachineKey 是设备机器公钥（Ed25519），用于签名认证与吊销追溯。
	MachineKey proto.MachineKey
	Addr4      string
	Addr6      string
	Online     bool
}

// 存储层错误。
var (
	ErrNotFound          = errors.New("store: not found")
	ErrInvalidDSN        = errors.New("store: invalid dsn")
	ErrUnsupportedDriver = errors.New("store: unsupported driver")
)

// Route 是一条子网路由记录。
type Route struct {
	NetID    uint32
	Dst      string
	Via      string
	Priority int
}

// RelayRegion 是持久化的中继区域表条目。
type RelayRegion struct {
	ID    uint32
	Name  string
	Hosts []string
}

// Store 是存储契约；一个 DSN 只允许一个写进程。
// 本次为 T2.4/T7.3 补齐"按名查网络"与"成员列举"两项能力（均为新增方法）。
type Store interface {
	Network(ctx context.Context, id uint32) (Network, error)
	NetworkByName(ctx context.Context, name string) (Network, error)
	UpsertNetwork(ctx context.Context, n Network) error
	DeviceByKey(ctx context.Context, netID uint32, key proto.NodeKey) (Device, error)
	// Devices 列出一个网络的全部设备（含吊销的，由调用方过滤）。
	Devices(ctx context.Context, netID uint32) ([]Device, error)
	UpsertDevice(ctx context.Context, d Device) error
	Routes(ctx context.Context, netID uint32) ([]Route, error)
	RelayRegions(ctx context.Context) ([]RelayRegion, error)
	UpsertRelayRegion(ctx context.Context, r RelayRegion) error
	Close() error
}

// Revoker 是 Store 的可选能力：吊销设备并列出已吊销节点。
// 独立成接口，避免强制所有后端实现吊销语义（T2.3）。
type Revoker interface {
	Revoke(ctx context.Context, netID uint32, key proto.NodeKey) error
	Revoked(ctx context.Context, netID uint32) ([]proto.NodeKey, error)
}
