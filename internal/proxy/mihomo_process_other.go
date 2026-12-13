//go:build !windows

package proxy

import "errors"

func startMihomoProcess(_, _, _ string) (<-chan error, error) { return nil, errUnsupported }
func localMihomoProcessExists() (bool, error)                 { return false, errors.New("unsupported platform") }
