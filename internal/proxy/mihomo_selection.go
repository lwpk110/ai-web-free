package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrInvalidMihomoPath indicates that an admin-supplied Mihomo executable path failed strict validation.
var ErrInvalidMihomoPath = errors.New("invalid mihomo executable path")

type MihomoCandidate struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Source string `json:"source,omitempty"`
}

type mihomoSelectionRecord struct {
	SelectedID string `json:"selected_id,omitempty"`
	CustomPath string `json:"custom_path,omitempty"`
}

func isAllowedMihomoExecutableName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "mihomo.exe", "verge-mihomo.exe", "verge-mihomo-alpha.exe":
		return true
	default:
		return false
	}
}

func mihomoCandidateID(path string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ToLower(path))))
}

// ValidateMihomoExecutablePath strictly validates that raw points to an existing local regular file
// using an absolute non-UNC path without symlinks and with a whitelisted Mihomo executable filename.
func ValidateMihomoExecutablePath(raw string) (string, error) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", fmt.Errorf("%w: 可执行文件路径包含非法字符", ErrInvalidMihomoPath)
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		trimmed = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	}
	if trimmed == "" {
		return "", fmt.Errorf("%w: 请输入本机 Mihomo 可执行文件路径", ErrInvalidMihomoPath)
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return "", fmt.Errorf("%w: 禁止使用 UNC 网络共享路径，请输入本机磁盘绝对路径", ErrInvalidMihomoPath)
	}

	cleaned := filepath.Clean(trimmed)
	if !filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, `\`) {
		return "", fmt.Errorf("%w: 可执行文件路径必须为本机绝对路径", ErrInvalidMihomoPath)
	}
	if !isAllowedMihomoExecutableName(filepath.Base(cleaned)) {
		return "", fmt.Errorf("%w: 仅允许指定 mihomo.exe、verge-mihomo.exe 或 verge-mihomo-alpha.exe", ErrInvalidMihomoPath)
	}

	lfi, err := os.Lstat(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: 指定的 Mihomo 可执行文件不存在", ErrInvalidMihomoPath)
		}
		return "", fmt.Errorf("%w: 无法访问指定的 Mihomo 可执行文件: %v", ErrInvalidMihomoPath, err)
	}
	if lfi.IsDir() {
		return "", fmt.Errorf("%w: 指定路径是目录，请输入具体的可执行文件路径", ErrInvalidMihomoPath)
	}
	if !lfi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: 指定路径必须是常规文件（不支持符号链接或特殊设备文件）", ErrInvalidMihomoPath)
	}

	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return "", fmt.Errorf("%w: 无法解析指定的 Mihomo 路径: %v", ErrInvalidMihomoPath, err)
	}
	if !strings.EqualFold(cleaned, resolved) {
		return "", fmt.Errorf("%w: 指定路径包含符号链接或重定向，出于安全限制已拒绝", ErrInvalidMihomoPath)
	}
	if !isAllowedMihomoExecutableName(filepath.Base(resolved)) {
		return "", fmt.Errorf("%w: 仅允许指定 mihomo.exe、verge-mihomo.exe 或 verge-mihomo-alpha.exe", ErrInvalidMihomoPath)
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: 指定路径必须是本机常规可执行文件", ErrInvalidMihomoPath)
	}
	return resolved, nil
}

func discoverMihomoCandidates() []MihomoCandidate {
	return mihomoCandidates(append(defaultMihomoCandidatePaths(), filepath.SplitList(os.Getenv("MIHOMO_TRUSTED_EXECUTABLES"))...))
}

func mihomoCandidates(paths []string) []MihomoCandidate {
	var result []MihomoCandidate
	seen := make(map[string]bool)
	for _, raw := range paths {
		resolved, err := ValidateMihomoExecutablePath(raw)
		if err != nil {
			continue
		}
		key := strings.ToLower(resolved)
		if !seen[key] {
			seen[key] = true
			result = append(result, MihomoCandidate{
				ID:     mihomoCandidateID(resolved),
				Path:   resolved,
				Source: "discovered",
			})
		}
	}
	return result
}

func (l *MihomoLauncher) mergedCandidates(customPath string) []MihomoCandidate {
	discovered := l.discover()
	result := make([]MihomoCandidate, 0, len(discovered)+1)
	seen := make(map[string]bool, len(discovered)+1)
	for _, c := range discovered {
		key := strings.ToLower(c.Path)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if c.Source == "" {
			c.Source = "discovered"
		}
		result = append(result, c)
	}
	if strings.TrimSpace(customPath) != "" {
		if resolved, err := l.validateExe(customPath); err == nil {
			key := strings.ToLower(resolved)
			if !seen[key] {
				seen[key] = true
				result = append(result, MihomoCandidate{
					ID:     mihomoCandidateID(resolved),
					Path:   resolved,
					Source: "custom",
				})
			}
		}
	}
	return result
}

func (l *MihomoLauncher) resolveSelection(st *MihomoLaunchStatus, configPath string) string {
	var saved mihomoSelectionRecord
	if l.selectionFile != "" {
		rec, exists, err := loadMihomoSelection(l.selectionFile)
		if err != nil {
			st.Candidates = l.mergedCandidates("")
			return "无法读取已保存的 Mihomo 部署选择"
		}
		if exists {
			saved = rec
			st.SelectedID = saved.SelectedID
			st.CustomPath = saved.CustomPath
		}
	}
	st.Candidates = l.mergedCandidates(saved.CustomPath)
	if st.SelectedID == "" && len(st.Candidates) == 1 {
		st.SelectedID = st.Candidates[0].ID
		st.implicitSelection = true
	}
	for _, candidate := range st.Candidates {
		if candidate.ID == st.SelectedID {
			st.Executable = candidate.Path
			st.WorkingDir = l.resolveWorkingDir(candidate.Path, configPath)
			return ""
		}
	}
	if st.SelectedID != "" {
		return "已选 Mihomo 部署已消失，请重新选择或更新路径；不会自动切换"
	}
	if len(st.Candidates) == 0 {
		return "未找到可信 Mihomo 部署，请在下方输入本机可执行文件路径或检查安装"
	}
	return "请选择要启动的 Mihomo 部署"
}

func (l *MihomoLauncher) hasCandidate(id, path string) bool {
	var customPath string
	if l.selectionFile != "" {
		if rec, exists, err := loadMihomoSelection(l.selectionFile); err == nil && exists {
			customPath = rec.CustomPath
		}
	}
	for _, candidate := range l.mergedCandidates(customPath) {
		if candidate.ID == id && (path == "" || path == candidate.Path) {
			return true
		}
	}
	return false
}

// Select accepts a candidate ID and shares the launch reservation.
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
	rec := mihomoSelectionRecord{SelectedID: id, CustomPath: st.CustomPath}
	if err := saveMihomoSelection(l.selectionFile, rec); err != nil {
		return fmt.Errorf("无法保存 Mihomo 部署选择: %w", err)
	}
	l.lastState, l.lastMessage = "", ""
	return nil
}

// SelectPath strictly validates and persists a local Mihomo executable path, then selects it.
func (l *MihomoLauncher) SelectPath(ctx context.Context, apiURL, secret, configPath, rawPath string) (MihomoLaunchStatus, error) {
	if !l.mu.TryLock() {
		return MihomoLaunchStatus{}, errors.New(l.busy(apiURL).Message)
	}
	defer l.mu.Unlock()
	st := l.status(ctx, apiURL, configPath, func() bool { return l.controllerReady(ctx, apiURL, secret) })
	if !st.Supported {
		return st, errors.New(st.Message)
	}
	if !st.CanSelect {
		return st, errors.New(st.SelectReason)
	}
	if ctx.Err() != nil {
		return st, ctx.Err()
	}
	resolved, err := l.validateExe(rawPath)
	if err != nil {
		return st, err
	}
	id := mihomoCandidateID(resolved)
	rec := mihomoSelectionRecord{SelectedID: id, CustomPath: resolved}
	if err := saveMihomoSelection(l.selectionFile, rec); err != nil {
		return st, fmt.Errorf("无法保存 Mihomo 可执行文件路径: %w", err)
	}
	l.lastState, l.lastMessage = "", ""
	updated := MihomoLaunchStatus{
		Supported:  true,
		CheckedAt:  st.CheckedAt,
		ConfigPath: configPath,
		CanSelect:  l.selectionFile != "",
	}
	selectionReason := l.resolveSelection(&updated, configPath)
	updated.State = MihomoLaunchNotRunning
	if selectionReason != "" {
		updated.State = MihomoLaunchNotFound
		updated.Message = selectionReason
	} else if configPath == "" || !l.configUsable(configPath) {
		updated.Message = "Mihomo 配置文件尚未生成，请先在下方同步订阅生成配置"
	} else {
		updated.CanStart = true
	}
	return updated, nil
}

func loadMihomoSelection(path string) (mihomoSelectionRecord, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return mihomoSelectionRecord{}, false, nil
		}
		return mihomoSelectionRecord{}, false, err
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return mihomoSelectionRecord{}, false, errors.New("empty selection file")
	}
	if strings.HasPrefix(trimmed, "{") {
		var rec mihomoSelectionRecord
		if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
			return mihomoSelectionRecord{}, false, err
		}
		rec.SelectedID = strings.TrimSpace(rec.SelectedID)
		rec.CustomPath = strings.TrimSpace(rec.CustomPath)
		if rec.SelectedID == "" && rec.CustomPath == "" {
			return mihomoSelectionRecord{}, false, errors.New("empty selection record")
		}
		return rec, true, nil
	}
	return mihomoSelectionRecord{SelectedID: trimmed}, true, nil
}

func saveMihomoSelection(path string, rec mihomoSelectionRecord) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".mihomo-selection-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())

	var payload string
	if strings.TrimSpace(rec.CustomPath) == "" {
		payload = strings.TrimSpace(rec.SelectedID) + "\n"
	} else {
		raw, marshalErr := json.Marshal(rec)
		if marshalErr != nil {
			_ = f.Close()
			return marshalErr
		}
		payload = string(raw) + "\n"
	}
	_, writeErr := f.WriteString(payload)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
