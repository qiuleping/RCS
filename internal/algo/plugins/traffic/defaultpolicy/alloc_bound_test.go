package defaultpolicy

import (
	"testing"
	"unsafe"

	"github.com/qiuleping/RCS/internal/algo"
)

// TestSingleAllocationBound 契约 7.4（v1.3）：单对象 ≤1MiB。
// 交通管制的输出切片按竞争者数 n 预分配；契约基线为 500 车，最坏 4 锁/车
// → n ≤ 2000，这里核算单次 make 的上限。
func TestSingleAllocationBound(t *testing.T) {
	const (
		limit = 1 << 20
		n     = 2000
	)
	cases := []struct {
		name  string
		bytes uintptr
	}{
		{"Grants", unsafe.Sizeof(algo.Grant{}) * n},
		{"Denials", unsafe.Sizeof(algo.Denial{}) * n},
		{"lockBuf(LockRef)", unsafe.Sizeof(algo.LockRef{}) * n * 4},
	}
	for _, c := range cases {
		if c.bytes > limit {
			t.Fatalf("%s 单次分配 %d B > 1MiB（契约 7.4 P1）", c.name, c.bytes)
		}
		t.Logf("%s = %d B (%.1f KiB)", c.name, c.bytes, float64(c.bytes)/1024)
	}
}
