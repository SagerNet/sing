//go:build unix

package portmap

import "syscall"

func setMulticastInterface(fd uintptr, local [4]byte) error {
	return syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, local)
}
