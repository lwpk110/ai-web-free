//go:build windows

package proxy

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func startMihomoProcess(exe, dir, config string) (<-chan error, error) {
	cmd := exec.Command(exe, "-d", dir, "-f", config)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait() }()
	return exit, nil
}

func localMihomoProcessExists() (bool, error) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		return false, syscall.EINVAL
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(root, "System32", "tasklist.exe"), "/FO", "CSV", "/NH")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	output, err := cmd.Output()
	if err != nil {
		return false, err
	}
	rows, err := csv.NewReader(bytes.NewReader(output)).ReadAll()
	if err != nil || len(rows) == 0 || len(rows[0]) < 5 {
		return false, errors.New("could not verify Windows process list")
	}
	for _, row := range rows {
		if name := strings.ToLower(row[0]); name == "mihomo.exe" || name == "verge-mihomo.exe" {
			return true, nil
		}
	}
	return false, nil
}
