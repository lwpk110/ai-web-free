//go:build !windows

package proxy

type launchProcess struct{}

func (p *launchProcess) alive() bool                            { return false }
func startMihomoProcess(_, _, _ string) (*launchProcess, error) { return nil, errUnsupported }
