//go:build windows

package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func startMihomoProcess(exe, dir, config, extCtl string) (<-chan error, error) {
	absConfig := config
	if abs, err := filepath.Abs(config); err == nil {
		absConfig = abs
	}
	absDir := dir
	if absDir != "" {
		if abs, err := filepath.Abs(absDir); err == nil {
			absDir = abs
		}
		if err := os.MkdirAll(absDir, 0700); err != nil {
			return nil, err
		}
	}
	args := []string{"-d", absDir, "-f", absConfig}
	if trimmedCtl := strings.TrimSpace(extCtl); trimmedCtl != "" {
		args = append(args, "-ext-ctl", trimmedCtl)
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = absDir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}

	var logPath string
	var logFile *os.File
	if absDir != "" {
		logPath = filepath.Join(absDir, "mihomo-launch.log")
		if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600); err == nil {
			logFile = f
			cmd.Stdout = f
			cmd.Stderr = f
		}
	}

	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, err
	}
	if logFile != nil {
		_ = logFile.Close()
	}
	exit := make(chan error, 1)
	go func() {
		waitErr := cmd.Wait()
		if waitErr != nil && logPath != "" {
			if detail := readMihomoLaunchErrorDetail(logPath); detail != "" {
				exit <- errors.New(detail)
				return
			}
		}
		exit <- waitErr
	}()
	return exit, nil
}

func readMihomoLaunchErrorDetail(logPath string) string {
	data, err := os.ReadFile(logPath)
	if err != nil || len(data) == 0 {
		return ""
	}
	if len(data) > 4096 {
		data = data[len(data)-4096:]
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if len(line) > 240 {
			line = line[:240] + "..."
		}
		return line
	}
	return ""
}

const windowsMihomoProcessQueryScript = `$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$items = @(Get-CimInstance Win32_Process -Filter "Name='mihomo.exe' OR Name='verge-mihomo.exe' OR Name='verge-mihomo-alpha.exe'" | ForEach-Object { [pscustomobject]@{ pid = [int]$_.ProcessId; name = [string]$_.Name; command_line = [string]$_.CommandLine } })
if ($items.Count -eq 0) { '[]' } else { ConvertTo-Json -InputObject $items -Compress }
`

func localMihomoProcessExists(ctx context.Context, runtimeDir, configPath string) (bool, error) {
	procs, err := listLocalMihomoProcesses(ctx)
	if err != nil {
		return false, err
	}
	return matchesInstanceMihomoProcess(procs, runtimeDir, configPath), nil
}

func listLocalMihomoProcesses(ctx context.Context) ([]mihomoProcessInfo, error) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		return nil, syscall.EINVAL
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	psExe := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(queryCtx, psExe, "-NoProfile", "-NonInteractive", "-Command", "-")
	cmd.Stdin = strings.NewReader(windowsMihomoProcessQueryScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	raw := bytes.TrimSpace(output)
	if len(raw) == 0 {
		return nil, errors.New("could not verify Windows process list")
	}
	if raw[0] == '{' {
		var single mihomoProcessInfo
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil, err
		}
		return []mihomoProcessInfo{single}, nil
	}
	var procs []mihomoProcessInfo
	if err := json.Unmarshal(raw, &procs); err != nil {
		return nil, err
	}
	return procs, nil
}
