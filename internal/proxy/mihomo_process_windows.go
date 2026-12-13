//go:build windows

package proxy

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

type launchProcess struct{ cmd *exec.Cmd }

func (p *launchProcess) alive() bool { return p != nil && p.cmd.ProcessState == nil }
func startMihomoProcess(exe, dir, config string) (*launchProcess, error) {
	cmd := exec.Command(exe, "-d", dir, "-f", config)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return &launchProcess{cmd: cmd}, nil
}

func localMihomoProcessExists() (bool, error) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		return false, syscall.EINVAL
	}
	cmd := exec.Command(filepath.Join(root, "System32", "tasklist.exe"), "/FO", "CSV", "/NH")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	output, err := cmd.Output()
	if err != nil {
		return false, err
	}
	for _, name := range [][]byte{[]byte(`"mihomo.exe"`), []byte(`"verge-mihomo.exe"`)} {
		if bytes.Contains(bytes.ToLower(output), bytes.ToLower(name)) {
			return true, nil
		}
	}
	return false, nil
}
