//go:build !windows

package proxy

import "errors"

type launchProcess struct{}

func (p *launchProcess) alive() bool                            { return false }
func startMihomoProcess(_, _, _ string) (*launchProcess, error) { return nil, errUnsupported }
func localMihomoProcessExists() (bool, error)                   { return false, errors.New("unsupported platform") }
