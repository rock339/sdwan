package control

// FrameType 是 WebSocket 控制通道的帧编号，沿用 candy 并做扩展。
type FrameType uint8

const (
	FrameAuth     FrameType = 0
	FrameForward  FrameType = 1
	FrameExptTun  FrameType = 2
	FrameUDP4Conn FrameType = 3
	FrameVMAC     FrameType = 4
	FrameDiscover FrameType = 5
	FrameRoute    FrameType = 6
	FrameMulti    FrameType = 7
	FrameJoin     FrameType = 8
	// 新增帧（终稿 §8.2）。
	FrameNetmap     FrameType = 9
	FrameKey        FrameType = 10
	FrameACL        FrameType = 11
	FrameRelayMap   FrameType = 12
	FrameRelayToken FrameType = 13
	FrameGeneral    FrameType = 255
)

// Frame 是控制通道的一个帧；各帧字段基线见终稿附录 A。
type Frame struct {
	Type    FrameType
	Payload []byte
}
