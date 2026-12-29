//go:build !darwin && !linux && !windows

package update

import (
	"errors"
	"time"
)

func startDetachedRelay(string, []string) error         { return errors.ErrUnsupported }
func waitForParentExit(int, int64, time.Duration) error { return errors.ErrUnsupported }
func launchDetachedTarget(string, []string, []string) error {
	return errors.ErrUnsupported
}
