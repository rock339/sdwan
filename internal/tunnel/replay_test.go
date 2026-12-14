package tunnel

import "testing"

func TestReplayWindowSequential(t *testing.T) {
	w := NewReplayWindow(ReplayWindowSize)
	for i := uint64(1); i <= 100; i++ {
		if !w.Accept(i) {
			t.Fatalf("counter %d 应被接受", i)
		}
	}
}

func TestReplayWindowRejectsDuplicate(t *testing.T) {
	w := NewReplayWindow(ReplayWindowSize)
	if !w.Accept(10) {
		t.Fatal("首次应接受")
	}
	if w.Accept(10) {
		t.Fatal("重复计数必须拒绝")
	}
}

func TestReplayWindowAcceptsReorderInWindow(t *testing.T) {
	w := NewReplayWindow(ReplayWindowSize)
	if !w.Accept(100) {
		t.Fatal("100 应接受")
	}
	for _, c := range []uint64{98, 99, 97, 1} {
		if !w.Accept(c) {
			t.Fatalf("窗口内乱序 %d 应接受", c)
		}
	}
	if w.Accept(99) {
		t.Fatal("已见过的 99 必须拒绝")
	}
}

func TestReplayWindowRejectsOutsideWindow(t *testing.T) {
	w := NewReplayWindow(64)
	if !w.Accept(1 << 20) {
		t.Fatal("大计数应接受")
	}
	if w.Accept((1 << 20) - 64) {
		t.Fatal("刚好落在窗口外沿的计数必须拒绝")
	}
	if !w.Accept((1 << 20) - 63) {
		t.Fatal("窗口内沿的计数应接受")
	}
}

func TestReplayWindowJumpResetsWindow(t *testing.T) {
	w := NewReplayWindow(64)
	if !w.Accept(5) {
		t.Fatal("5 应接受")
	}
	if !w.Accept(5 + 64 + 100) {
		t.Fatal("跨越整个窗口的新计数应接受")
	}
	if w.Accept(6) {
		t.Fatal("窗口重置后旧计数必须拒绝")
	}
}

func TestReplayWindowRejectsZero(t *testing.T) {
	w := NewReplayWindow(0)
	if w.Accept(0) {
		t.Fatal("计数器 0 必须拒绝")
	}
	if !w.Accept(1) {
		t.Fatal("计数器 1 应接受")
	}
}

func TestReplayWindowBoundary(t *testing.T) {
	const size = 128
	w := NewReplayWindow(size)
	if !w.Accept(size) {
		t.Fatalf("首帧 %d 应接受", size)
	}
	// 1..size-1 全部落在窗口内，应逐个接受。
	for i := uint64(1); i < size; i++ {
		if !w.Accept(i) {
			t.Fatalf("窗口内 %d 应接受", i)
		}
	}
	// 再推一帧，最老的 1 掉出窗口。
	if !w.Accept(size + 1) {
		t.Fatal("size+1 应接受")
	}
	if w.Accept(1) {
		t.Fatal("掉出窗口的 1 必须拒绝")
	}
}
