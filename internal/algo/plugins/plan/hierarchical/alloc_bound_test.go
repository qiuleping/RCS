package hierarchical

import (
	"testing"
	"unsafe"
)

// TestSingleAllocationBound 契约 7.4（v1.3）：单对象 ≤1MiB，违反为 P1。
// 这里对插件内所有“固定分块”分配点做编译期尺寸核算，防止后续调大常量越线。
func TestSingleAllocationBound(t *testing.T) {
	const limit = 1 << 20
	cases := []struct {
		name  string
		bytes uintptr
	}{
		{"stateRec 分块", unsafe.Sizeof(stateRec{}) * stateChunkSize},
		{"pathStep 分块", unsafe.Sizeof(pathStep{}) * stepChunk},
		{"queue item 分块", unsafe.Sizeof(item{}) * queueChunk},
	}
	for _, c := range cases {
		if c.bytes > limit {
			t.Fatalf("%s 单次分配 %d B > 1MiB（契约 7.4 P1）", c.name, c.bytes)
		}
		t.Logf("%s = %d B (%.1f KiB)", c.name, c.bytes, float64(c.bytes)/1024)
	}
}
