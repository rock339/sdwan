package tunnel

import "sync"

// ReplayWindowSize 是生产环境使用的窗口大小（包/方向）。
const ReplayWindowSize = 2048

// replayWindow 是 2048 位滑动窗口：位索引 0 对应当前最大计数。
// counter 从 1 开始，0 视为非法（保留未用）。
type replayWindow struct {
	mu    sync.Mutex
	size  uint64
	words []uint64
	max   uint64
}

// NewReplayWindow 构造重放窗口，size 为窗口位数（生产参数见 ReplayWindowSize）。
func NewReplayWindow(size int) ReplayWindow {
	if size <= 0 {
		size = ReplayWindowSize
	}
	return &replayWindow{
		size:  uint64(size),
		words: make([]uint64, (size+63)/64),
	}
}

// Accept 判断一个计数器是否可接受；接受后记录该计数。
func (w *replayWindow) Accept(counter uint64) bool {
	if counter == 0 {
		return false
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.max == 0 {
		w.max = counter
		w.set(0)
		return true
	}

	if counter > w.max {
		// 前移窗口：新计数落在位 0，旧计数整体后移。
		w.shift(counter - w.max)
		w.max = counter
		w.set(0)
		return true
	}

	idx := w.max - counter
	if idx >= w.size {
		return false
	}
	if w.bit(idx) {
		return false
	}
	w.set(idx)
	return true
}

// shift 把已有位整体后移 n 位，超出窗口的位直接丢弃。
func (w *replayWindow) shift(n uint64) {
	if n == 0 {
		return
	}
	if n >= w.size {
		for i := range w.words {
			w.words[i] = 0
		}
		return
	}

	wordShift := int(n / 64)
	bitShift := uint(n % 64)
	for i := len(w.words) - 1; i >= 0; i-- {
		var v uint64
		if src := i - wordShift; src >= 0 {
			v = w.words[src] << bitShift
			if bitShift != 0 && src-1 >= 0 {
				v |= w.words[src-1] >> (64 - bitShift)
			}
		}
		w.words[i] = v
	}
}

func (w *replayWindow) bit(i uint64) bool {
	return w.words[i/64]&(1<<(i%64)) != 0
}

func (w *replayWindow) set(i uint64) {
	w.words[i/64] |= 1 << (i % 64)
}
