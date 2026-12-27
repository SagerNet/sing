package control

import (
	"net"
	"net/netip"
	"strconv"
	"sync"

	E "github.com/sagernet/sing/common/exceptions"
	"github.com/sagernet/sing/common/x/list"
)

var _ InterfaceFinder = (*DefaultInterfaceFinder)(nil)

type DefaultInterfaceFinder struct {
	listInterfaces func() ([]Interface, error)
	access         sync.RWMutex
	interfaces     []Interface
	callbackAccess sync.Mutex
	callbacks      list.List[InterfaceUpdateCallback]
}

func NewDefaultInterfaceFinder() *DefaultInterfaceFinder {
	return &DefaultInterfaceFinder{}
}

func NewInterfaceFinder(listInterfaces func() ([]Interface, error)) *DefaultInterfaceFinder {
	return &DefaultInterfaceFinder{listInterfaces: listInterfaces}
}

func (f *DefaultInterfaceFinder) load() ([]Interface, error) {
	if f.listInterfaces != nil {
		return f.listInterfaces()
	}
	return Interfaces()
}

func (f *DefaultInterfaceFinder) Update() error {
	interfaces, err := f.load()
	if err != nil {
		return err
	}
	f.UpdateInterfaces(interfaces)
	return nil
}

func Interfaces() ([]Interface, error) {
	netIfs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	interfaces := make([]Interface, len(netIfs))
	for i, netIf := range netIfs {
		interfaces[i], err = InterfaceFromNet(netIf)
		if err != nil {
			return nil, err
		}
	}
	return interfaces, nil
}

func (f *DefaultInterfaceFinder) UpdateInterfaces(interfaces []Interface) {
	f.access.Lock()
	f.interfaces = interfaces
	f.access.Unlock()
	f.callbackAccess.Lock()
	callbacks := f.callbacks.Array()
	f.callbackAccess.Unlock()
	for _, callback := range callbacks {
		callback(interfaces)
	}
}

func (f *DefaultInterfaceFinder) Interfaces() []Interface {
	f.access.RLock()
	defer f.access.RUnlock()
	return f.interfaces
}

func (f *DefaultInterfaceFinder) RegisterInterfaceUpdateCallback(callback InterfaceUpdateCallback) *list.Element[InterfaceUpdateCallback] {
	f.callbackAccess.Lock()
	defer f.callbackAccess.Unlock()
	return f.callbacks.PushBack(callback)
}

func (f *DefaultInterfaceFinder) UnregisterInterfaceUpdateCallback(element *list.Element[InterfaceUpdateCallback]) {
	f.callbackAccess.Lock()
	defer f.callbackAccess.Unlock()
	f.callbacks.Remove(element)
}

func (f *DefaultInterfaceFinder) ByName(name string) (*Interface, error) {
	return f.lookup(func(iif Interface) bool { return iif.Name == name })
}

func (f *DefaultInterfaceFinder) ByIndex(index int) (*Interface, error) {
	return f.lookup(func(iif Interface) bool { return iif.Index == index })
}

func (f *DefaultInterfaceFinder) lookup(match func(Interface) bool) (*Interface, error) {
	for _, iif := range f.Interfaces() {
		if match(iif) {
			return &iif, nil
		}
	}
	interfaces, err := f.load()
	if err != nil {
		return nil, err
	}
	for _, iif := range interfaces {
		if match(iif) {
			f.UpdateInterfaces(interfaces)
			return &iif, nil
		}
	}
	return nil, &net.OpError{Op: "route", Net: "ip+net", Addr: &net.IPAddr{}, Err: E.New("no such network interface")}
}

func (f *DefaultInterfaceFinder) ByAddr(addr netip.Addr) (*Interface, error) {
	if addr.Zone() != "" {
		index, err := strconv.Atoi(addr.Zone())
		if err == nil {
			return f.ByIndex(index)
		}
		return f.ByName(addr.Zone())
	}
	f.access.RLock()
	defer f.access.RUnlock()
	for _, netInterface := range f.interfaces {
		if netInterface.Flags&net.FlagRunning == 0 {
			continue
		}
		for _, prefix := range netInterface.Addresses {
			if prefix.Addr() == addr {
				return &netInterface, nil
			}
		}
	}
	for _, netInterface := range f.interfaces {
		if netInterface.Flags&net.FlagRunning == 0 {
			continue
		}
		for _, prefix := range netInterface.Addresses {
			if prefix.Addr().Is6() && prefix.Addr().IsLinkLocalUnicast() {
				continue
			}
			if prefix.Contains(addr) {
				return &netInterface, nil
			}
		}
	}
	return nil, &net.OpError{Op: "route", Net: "ip+net", Source: nil, Addr: &net.IPAddr{IP: addr.AsSlice()}, Err: E.New("no such network interface")}
}
