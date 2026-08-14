//go:build linux || darwin

package directory

import (
	"os"
	"syscall"
)

const atomicPlatformSupported = true

func lockFile(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
}
