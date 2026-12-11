package cache

import "testing"

func TestVersionChanged(t *testing.T) {
	t.Parallel()
	if VersionChanged(0, 0) {
		t.Fatal("same version must not be stale")
	}
	if !VersionChanged(5, 6) {
		t.Fatal("bumped version must be stale")
	}
	if !VersionChanged(5, 0) {
		t.Fatal("marker reset (e.g. expiry) must be stale — captured must match")
	}
}

// 编译期纪律：Version 就是 int64 的别名——域的换算边界与机制的比较面
// 只有一种形态，杜绝 int64/string 表示漂移。
func TestVersionIsInt64Alias(t *testing.T) {
	t.Parallel()
	var v Version = int64(42)
	var raw int64 = v // 无转换赋值：别名保证同型
	if raw != 42 {
		t.Fatalf("raw=%d", raw)
	}
}
