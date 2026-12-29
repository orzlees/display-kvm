//go:build !darwin && !linux && !windows

package update

func platformProcessStartTime(int) (int64, bool) {
	return 0, false
}
