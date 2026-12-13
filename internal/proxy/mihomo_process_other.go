//go:build !windows

package proxy

import (
	"context"
	"errors"
)

func startMihomoProcess(_, _, _, _ string) (<-chan error, error) { return nil, errUnsupported }
func localMihomoProcessExists(_ context.Context, _, _ string) (bool, error) {
	return false, errors.New("unsupported platform")
}
