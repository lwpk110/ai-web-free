//go:build windows

package proxy

import (
	"os/exec"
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
	return &launchProcess{cmd: cmd}, nil
}
