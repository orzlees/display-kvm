//go:build !darwin && !linux && !windows

package update

import "errors"

func platformDarwinSwap(string, string) error           { return errors.ErrUnsupported }
func platformLinuxExchange(string, string) error        { return errors.ErrUnsupported }
func platformWinMoveFileEx(string, string, bool) error  { return errors.ErrUnsupported }
func isPlatformTransientShareErr(error) bool            { return false }
