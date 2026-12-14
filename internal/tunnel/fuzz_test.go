package tunnel

import "testing"

// FuzzParseHeader 保证任意输入都不会 panic，且解析成功时长度/类型一定合法。
func FuzzParseHeader(f *testing.F) {
	f.Add([]byte(nil))
	f.Add(make([]byte, HeaderLen))
	f.Add(make([]byte, HeaderLen-1))

	valid, err := MarshalHeader(Frame{Type: FrameData, KeyID: 1, Counter: 1})
	if err != nil {
		f.Fatalf("MarshalHeader: %v", err)
	}
	f.Add(valid)
	f.Add(append(append([]byte(nil), valid...), 0, 1, 2))

	f.Fuzz(func(t *testing.T, data []byte) {
		fr, err := ParseHeader(data)
		if err != nil {
			return
		}
		if len(data) < HeaderLen {
			t.Fatalf("接受了过短帧: %d", len(data))
		}
		if !fr.Type.valid() {
			t.Fatalf("接受了未知帧类型: %#x", byte(fr.Type))
		}
		if len(fr.Payload) != len(data)-HeaderLen {
			t.Fatalf("payload len = %d, want %d", len(fr.Payload), len(data)-HeaderLen)
		}
	})
}
