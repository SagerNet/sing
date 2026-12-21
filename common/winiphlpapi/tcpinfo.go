//go:build windows

package winiphlpapi

import "github.com/sagernet/sing/common/internal/winsock"

const SioTcpInfo = winsock.SioTcpInfo

type TcpInfoV0 = winsock.TcpInfoV0

func GetTcpInfo(fd uintptr) (*TcpInfoV0, error) {
	return winsock.GetTcpInfo(fd)
}
