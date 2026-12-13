package proxy

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type MihomoCandidate struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

func discoverMihomoCandidates() []MihomoCandidate {
	return mihomoCandidates(append(defaultMihomoCandidatePaths(), filepath.SplitList(os.Getenv("MIHOMO_TRUSTED_EXECUTABLES"))...))
}

func mihomoCandidates(paths []string) []MihomoCandidate {
	var result []MihomoCandidate
	seen := make(map[string]bool)
	for _, path := range paths {
		path = filepath.Clean(strings.TrimSpace(path))
		name := strings.ToLower(filepath.Base(path))
		if !filepath.IsAbs(path) || strings.HasPrefix(path, `\`) || (name != "mihomo.exe" && name != "verge-mihomo.exe") {
			continue
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !strings.EqualFold(path, resolved) {
			continue
		}
		if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		key := strings.ToLower(path)
		if !seen[key] {
			seen[key] = true
			result = append(result, MihomoCandidate{ID: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), Path: path})
		}
	}
	return result
}

func (l *MihomoLauncher) resolveSelection(st *MihomoLaunchStatus) string {
	st.Candidates = l.discover()
	if l.selectionFile != "" {
		data, err := os.ReadFile(l.selectionFile)
		if !errors.Is(err, os.ErrNotExist) {
			if err != nil || strings.TrimSpace(string(data)) == "" {
				return "无法读取已保存的 Mihomo 部署选择"
			}
			st.SelectedID = strings.TrimSpace(string(data))
		}
	}
	if st.SelectedID == "" && len(st.Candidates) == 1 {
		st.SelectedID = st.Candidates[0].ID
		st.implicitSelection = true
	}
	for _, candidate := range st.Candidates {
		if candidate.ID == st.SelectedID {
			st.Executable, st.WorkingDir = candidate.Path, filepath.Dir(candidate.Path)
			return ""
		}
	}
	if st.SelectedID != "" {
		return "已选 Mihomo 部署已消失，请重新选择；不会自动切换"
	}
	if len(st.Candidates) == 0 {
		return "未找到可信 Mihomo 部署，请检查安装或部署端配置"
	}
	return "请选择要启动的 Mihomo 部署"
}

func (l *MihomoLauncher) hasCandidate(id, path string) bool {
	for _, candidate := range l.discover() {
		if candidate.ID == id && (path == "" || path == candidate.Path) {
			return true
		}
	}
	return false
}

// Select accepts an ID only and shares the launch reservation.
func (l *MihomoLauncher) Select(ctx context.Context, apiURL, secret, configPath, id string) error {
	if !l.mu.TryLock() {
		return errors.New(l.busy(apiURL).Message)
	}
	defer l.mu.Unlock()
	st := l.status(ctx, apiURL, configPath, func() bool { return l.controllerReady(ctx, apiURL, secret) })
	if !st.Supported {
		return errors.New(st.Message)
	}
	if !st.CanSelect {
		return errors.New(st.SelectReason)
	}
	if ctx.Err() != nil || !l.hasCandidate(id, "") {
		return errors.New("Mihomo 部署候选不存在或已失效，请刷新状态")
	}
	if err := saveMihomoSelection(l.selectionFile, id); err != nil {
		return fmt.Errorf("无法保存 Mihomo 部署选择: %w", err)
	}
	l.lastState, l.lastMessage = "", ""
	return nil
}

func saveMihomoSelection(path, id string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".mihomo-selection-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString(id + "\n")
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
