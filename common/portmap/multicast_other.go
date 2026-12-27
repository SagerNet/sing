//go:build !(unix || windows)

package portmap

import "os"

func setMulticastInterface(fd uintptr, local [4]byte) error {
	return os.ErrInvalid
}
