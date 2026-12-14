package sdwanmobile

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"

	"golang.org/x/crypto/curve25519"

	"sdwan/internal/proto"
)

// KeyMaterial 是新生成的设备密钥对（base64）。
// 私钥只返回给宿主一次，由 Android Keystore / iOS Keychain 加密保管，Go 侧不落盘。
type KeyMaterial struct {
	MachineKey string `json:"machineKey"`
	MachinePub string `json:"machinePub"`
	NodeKey    string `json:"nodeKey"`
	NodePub    string `json:"nodePub"`
}

// GenerateKeys 生成 Ed25519 机器密钥与 X25519 节点密钥，返回 JSON。
// 放在 Go 侧生成是为了复用引擎同一套曲线实现，避免依赖 Android/iOS 的算法支持差异。
func GenerateKeys() (string, error) {
	machinePub, machinePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	var nodePriv proto.NodeKey
	if _, err := rand.Read(nodePriv[:]); err != nil {
		return "", err
	}
	nodePub, err := curve25519.X25519(nodePriv[:], curve25519.Basepoint)
	if err != nil {
		return "", err
	}

	m := KeyMaterial{
		MachineKey: base64.StdEncoding.EncodeToString(machinePriv),
		MachinePub: base64.StdEncoding.EncodeToString(machinePub),
		NodeKey:    base64.StdEncoding.EncodeToString(nodePriv[:]),
		NodePub:    base64.StdEncoding.EncodeToString(nodePub),
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
