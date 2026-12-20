package gateway

import "net"

// Wrapper for calls into the go "net" library that can be mocked for tests
type interfaceGetter interface {
	InterfaceByName(name string) (*net.Interface, error)
	InterfaceByIndex(index int) (*net.Interface, error)
	Addrs(iface *net.Interface) ([]net.Addr, error)
}

// Concrete implementation of above interface
type interfaceGetterImpl struct{}

func (*interfaceGetterImpl) InterfaceByName(name string) (*net.Interface, error) {
	return net.InterfaceByName(name)
}

func (*interfaceGetterImpl) InterfaceByIndex(index int) (*net.Interface, error) {
	return net.InterfaceByIndex(index)
}

func (*interfaceGetterImpl) Addrs(iface *net.Interface) ([]net.Addr, error) {
	return iface.Addrs()
}
