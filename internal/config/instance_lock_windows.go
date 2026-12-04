//go:build windows

package config

import (
	"os"

	"golang.org/x/sys/windows"
)

// Windows LockFileEx 属于强制锁，把 1 字节哨兵锁偏移放到 JSON 元数据之后，
// 确保竞争方在锁失败后仍能读取文件开头记录的占用方 PID、Worktree 与端口信息。
const instanceLockSentinelOffset uint32 = 0x7FFFFFF0

func tryLockFileExclusive(f *os.File) error {
	var ov windows.Overlapped
	ov.Offset = instanceLockSentinelOffset
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		&ov,
	)
}

func unlockFileExclusive(f *os.File) error {
	var ov windows.Overlapped
	ov.Offset = instanceLockSentinelOffset
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
}
