package config

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// InstanceLockInfo 记录当前持有 DataRoot 排他锁的实例元数据，便于并发冲突时定位进程。
type InstanceLockInfo struct {
	PID       int    `json:"pid"`
	Worktree  string `json:"worktree"`
	DataRoot  string `json:"data_root"`
	Port      string `json:"port"`
	StartedAt string `json:"started_at"`
}

// InstanceLock 表示数据目录级别的内核排他锁；进程崩溃或强杀时由操作系统内核自动回收。
type InstanceLock struct {
	path string
	file *os.File
	info InstanceLockInfo
}

// AcquireInstanceLock 对 <DataRoot>/data/.instance.lock 获取非阻塞排他锁。
// 若已有活跃实例占用同一 DataRoot，将读取其元数据并返回可操作的错误提示；
// 显式设置 AI_WEB_FREE_ALLOW_SHARED_WRITE=true 时跳过锁定并打印告警。
func AcquireInstanceLock(rp RuntimePaths, port string) (*InstanceLock, error) {
	if getBoolEnv("AI_WEB_FREE_ALLOW_SHARED_WRITE", false) {
		log.Printf("[InstanceLock] 警告: 已设置 AI_WEB_FREE_ALLOW_SHARED_WRITE=true，跳过 DataRoot (%s) 单实例排他锁校验", rp.DataRoot)
		return nil, nil
	}

	lockPath := strings.TrimSpace(rp.LockFile)
	if lockPath == "" {
		lockPath = filepath.Join(rp.DataRoot, "data", ".instance.lock")
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0755); err != nil {
		return nil, fmt.Errorf("创建实例锁目录失败 (%s): %w", filepath.Dir(lockPath), err)
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("打开实例锁文件失败 (%s): %w", lockPath, err)
	}

	if lockErr := tryLockFileExclusive(f); lockErr != nil {
		var holder InstanceLockInfo
		_, _ = f.Seek(0, io.SeekStart)
		raw, _ := io.ReadAll(io.LimitReader(f, 4096))
		_ = json.Unmarshal(raw, &holder)
		_ = f.Close()

		dataRoot := rp.DataRoot
		if holder.DataRoot != "" {
			dataRoot = holder.DataRoot
		}
		if holder.PID > 0 {
			return nil, fmt.Errorf(
				"检测到另一活跃实例正在占用同一数据目录 DataRoot=%s（PID=%d, Worktree=%s, Port=%s, StartedAt=%s）。\n"+
					"请任选其一处理：\n"+
					"  1) 停止占用实例后再启动（make stop）；\n"+
					"  2) 设置 AI_WEB_FREE_ISOLATED=true 或执行 make dev-sandbox 切入独立纯净沙盒；\n"+
					"  3) 如确需并发读写，可显式设置 AI_WEB_FREE_ALLOW_SHARED_WRITE=true 强制放行",
				dataRoot, holder.PID, holder.Worktree, holder.Port, holder.StartedAt,
			)
		}
		return nil, fmt.Errorf(
			"无法获取数据目录实例锁 (%s): %v。\n"+
				"请确认没有其他实例正在运行，或设置 AI_WEB_FREE_ISOLATED=true 切入独立沙盒（应急放行: AI_WEB_FREE_ALLOW_SHARED_WRITE=true）",
			lockPath, lockErr,
		)
	}

	info := InstanceLockInfo{
		PID:       os.Getpid(),
		Worktree:  rp.WorkDir,
		DataRoot:  rp.DataRoot,
		Port:      strings.TrimSpace(port),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	payload, _ := json.MarshalIndent(info, "", "  ")
	payload = append(payload, '\n')

	_ = f.Truncate(0)
	_, _ = f.Seek(0, io.SeekStart)
	_, _ = f.Write(payload)
	_ = f.Sync()

	return &InstanceLock{
		path: lockPath,
		file: f,
		info: info,
	}, nil
}

// Info 返回当前持锁实例的元数据。
func (l *InstanceLock) Info() InstanceLockInfo {
	if l == nil {
		return InstanceLockInfo{}
	}
	return l.info
}

// Path 返回锁文件路径。
func (l *InstanceLock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Release 释放内核排他锁并关闭文件句柄（保留 .instance.lock 文件本身避免并发创建/删除竞态）。
func (l *InstanceLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := unlockFileExclusive(l.file)
	closeErr := l.file.Close()
	l.file = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
