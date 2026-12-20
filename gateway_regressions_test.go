package gateway

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/mock"
)

func TestLinuxProcRegressions(t *testing.T) {
	t.Run("native endian decode, flags, wildcard, and dedupe", func(t *testing.T) {
		gwBytes := []byte{192, 168, 8, 1}
		gwHex := fmt.Sprintf("%08X", binary.NativeEndian.Uint32(gwBytes))
		table := []byte(fmt.Sprintf(
			"Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n"+
				"*\t00000000\t00000000\t0201\t0\t0\t10\t00000000\t0\t0\t0\n"+
				"eth0\t00000000\t%s\t0002\t0\t0\t20\t00000000\t0\t0\t0\n"+ // down (no RTF_UP)
				"eth0\t00000000\t%s\t0003\t0\t0\t100\t00000000\t0\t0\t0\n"+
				"eth1\t00000000\t%s\t0003\t0\t0\t200\t00000000\t0\t0\t0\n", // duplicate
			gwHex, gwHex, gwHex,
		))

		ips, err := parseLinuxGatewayIPs(table)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ips) != 1 || ips[0].String() != "192.168.8.1" {
			t.Fatalf("got %v, want [192.168.8.1]", ips)
		}
	})

	t.Run("IPv6 skips src_prefix, reject, and sorts by metric", func(t *testing.T) {
		table := []byte(
			"00000000000000000000000000000000 00 20010db8000000000000000000000000 40 fe800000000000000000000000000099 00000001 00000000 00000000 00000003 eth0\n" +
				"00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000088 00000002 00000000 00000000 00000203 eth0\n" +
				"00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000002 00000200 00000000 00000000 00000003 eth1\n" +
				"00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000064 00000000 00000000 00000003 eth0\n",
		)

		ips, err := parseLinuxIPv6GatewayIPs(table)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ips) != 2 || ips[0].String() != "fe80::1" || ips[1].String() != "fe80::2" {
			t.Fatalf("got %v, want [fe80::1 fe80::2]", ips)
		}
	})
}

func TestWindowsRegressions(t *testing.T) {
	t.Run("IPv4 ignores non-zero netmask, skips On-link in interface, handles non-ASCII bytes, and dedupes", func(t *testing.T) {
		// CP866-like two-word non-ASCII token starting with 0x82 and 0x85.
		cp866OnLink := string([]byte{0x82, 0xA0, ' ', 0x85, 0xA1})
		table := []byte(fmt.Sprintf(`
===========================================================================
Interface List
  1 ........................... Loopback
===========================================================================
IPv4 Route Table
===========================================================================
Active Routes:
Network Destination        Netmask          Gateway       Interface  Metric
          0.0.0.0        128.0.0.0         10.8.0.1        10.8.0.2      1
          0.0.0.0          0.0.0.0         %s       10.8.0.6      3
          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.10     25
          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.11     50
===========================================================================
Persistent Routes:
  None
`, cp866OnLink))

		ips, err := parseWindowsGatewayIPs(table)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ips) != 1 || ips[0].String() != "192.168.1.1" {
			t.Fatalf("got %v, want [192.168.1.1]", ips)
		}

		ifaces, err := parseWindowsInterfaceIP(table)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ifaces) != 2 || ifaces[0].String() != "192.168.1.10" {
			t.Fatalf("got %v, want first 192.168.1.10", ifaces)
		}
	})

	t.Run("IPv4 empty None returns ErrNoGateway", func(t *testing.T) {
		table := []byte(`
===========================================================================
Interface List
  1 ........................... Loopback
===========================================================================
IPv4 Route Table
===========================================================================
Active Routes:
  None
Persistent Routes:
  None
`)
		_, err := parseWindowsGatewayIPs(table)
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}
	})

	t.Run("IPv6 supports non-English/Spanish locale, strips zone, sorts by metric, and ignores Persistent Routes", func(t *testing.T) {
		table := []byte(`
===========================================================================
IPv6-Routentabelle
===========================================================================
Aktive Routen:
 If Metrik Netzwerkziel             Gateway
  9      5  ::/0                    Auf Verbindung
 12    600  ::/0                    fe80::7%12
  8     25  ::/0                    fe80::1
===========================================================================
Ständige Routen:
  7      1  ::/0                    fe80::dead
`)
		ips, err := parseWindowsIPv6GatewayIPs(table)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ips) != 2 || ips[0].String() != "fe80::1" || ips[1].String() != "fe80::7" {
			t.Fatalf("got %v, want [fe80::1 fe80::7]", ips)
		}

		mockGetter := newMockinterfaceGetter(t)
		mockGetter.On("InterfaceByIndex", 8).Return(&net.Interface{Index: 8, Name: "eth0"}, nil)
		mockGetter.On("Addrs", mock.AnythingOfType("*net.Interface")).Return([]net.Addr{
			&net.IPNet{IP: net.ParseIP("2001:db8::8"), Mask: net.CIDRMask(64, 128)},
		}, nil)

		ifaceIP, err := parseWindowsIPv6InterfaceIPImpl(table, mockGetter)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ifaceIP.String() != "2001:db8::8" {
			t.Fatalf("got %s, want 2001:db8::8", ifaceIP)
		}
	})

	t.Run("IPv6 empty Active Routes does not bleed into Persistent Routes", func(t *testing.T) {
		table := []byte(`
===========================================================================
IPv6 Route Table
===========================================================================
Active Routes:
  None
Persistent Routes:
  7      1  ::/0                    fe80::dead
`)
		_, err := parseWindowsIPv6GatewayIPs(table)
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}
	})
}

func TestUnixAndSolarisRegressions(t *testing.T) {
	t.Run("OpenBSD Iface header and R/B flags", func(t *testing.T) {
		table := []byte(`
Routing tables

Internet:
Destination        Gateway            Flags   Refs      Use   Mtu  Prio Iface
default            127.0.0.1          UGR        0        0 32768     8 lo0
default            127.0.0.1          UGB        0        0 32768     8 lo0
default            192.0.2.1          UGS        5     1000     -     8 em0
default            192.0.2.1          UGS        1       10     -    16 em1
`)
		ips, err := parseUnixGatewayIPs(table)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ips) != 1 || ips[0].String() != "192.0.2.1" {
			t.Fatalf("got %v, want [192.0.2.1]", ips)
		}

		mockGetter := newMockinterfaceGetter(t)
		mockGetter.On("InterfaceByName", "em0").Return(&net.Interface{Name: "em0"}, nil)
		mockGetter.On("Addrs", mock.AnythingOfType("*net.Interface")).Return([]net.Addr{
			&net.IPNet{IP: net.ParseIP("192.0.2.10"), Mask: net.CIDRMask(24, 32)},
		}, nil)
		ifaceIP, err := parseUnixInterfaceIPImpl(table, mockGetter)
		if err != nil || ifaceIP.String() != "192.0.2.10" {
			t.Fatalf("got %v, err=%v; want 192.0.2.10", ifaceIP, err)
		}
	})

	t.Run("IPv4 does not fall through into Internet6 and IPv6 uses Internet6", func(t *testing.T) {
		table := []byte(`
Routing tables

Internet:
Destination        Gateway            Flags           Netif
127.0.0.1          127.0.0.1          UH                lo0

Internet6:
Destination        Gateway            Flags           Netif
default            fe80::1            UGSc              en5
`)
		_, err := parseUnixGatewayIPs(table)
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}

		mockGetter := newMockinterfaceGetter(t)
		mockGetter.On("InterfaceByName", "en5").Return(&net.Interface{Name: "en5"}, nil)
		mockGetter.On("Addrs", mock.AnythingOfType("*net.Interface")).Return([]net.Addr{
			&net.IPNet{IP: net.ParseIP("2001:db8::5"), Mask: net.CIDRMask(64, 128)},
		}, nil)
		ifaceIP, err := parseUnixInterfaceIPv6Impl(table, mockGetter)
		if err != nil || ifaceIP.String() != "2001:db8::5" {
			t.Fatalf("got %v, err=%v; want 2001:db8::5", ifaceIP, err)
		}
	})

	t.Run("parseUnixInterfaceIPv6 without Internet6 returns ErrNoGateway", func(t *testing.T) {
		table := []byte(`
Internet:
Destination        Gateway            Flags           Netif
default            192.0.2.1          UGSc              en0
`)
		_, err := parseUnixInterfaceIPv6Impl(table, newMockinterfaceGetter(t))
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}
	})

	t.Run("short row with high header index does not panic", func(t *testing.T) {
		table := []byte(`
Destination Gateway X Y Flags Netif
default 192.0.2.1 UG en0
`)
		_, err := parseUnixGatewayIPs(table)
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}
	})

	t.Run("Solaris IPv6 without IPv6 section returns ErrNoGateway and rejects IPv4", func(t *testing.T) {
		ipv4Only := []byte(`
Routing Table: IPv4
Destination Gateway Flags Interface
default 192.0.2.1 UG net0
`)
		_, err := parseSolarisIPv6GatewayIPs(ipv4Only)
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}

		_, err = parseSolarisIPv6InterfaceIPImpl(ipv4Only, newMockinterfaceGetter(t))
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}

		mixed := []byte(`
Routing Table: IPv6
Destination/Mask Gateway Flags If
default 192.0.2.1 UG net0
default fe80::1 UG net0
default fe80::1 UG net1
`)
		ips, err := parseSolarisIPv6GatewayIPs(mixed)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(ips) != 1 || ips[0].String() != "fe80::1" {
			t.Fatalf("got %v, want [fe80::1]", ips)
		}
	})

	t.Run("Solaris IPv6-only does not match IPv4 interface and Solaris IPv6 skips :: and empty iface", func(t *testing.T) {
		ipv6Only := []byte(`
Routing Table: IPv6
Destination/Mask Gateway Flags If
default fe80::1 UG net0
`)
		_, err := parseUnixInterfaceIPImpl(ipv6Only, newMockinterfaceGetter(t))
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}

		mixed := []byte(`
Routing Table: IPv6
Destination/Mask Gateway Flags Ref Use If
default :: UG 1 0 net0
default 192.0.2.1 UG 1 0 bad0
default fe80::1 UG 1 0
default fe80::2 UG 1 0 net1
`)
		mockGetter := newMockinterfaceGetter(t)
		mockGetter.On("InterfaceByName", "net1").Return(&net.Interface{Name: "net1"}, nil)
		mockGetter.On("Addrs", mock.AnythingOfType("*net.Interface")).Return([]net.Addr{
			&net.IPNet{IP: net.ParseIP("2001:db8::2"), Mask: net.CIDRMask(64, 128)},
		}, nil)
		ip, err := parseSolarisIPv6InterfaceIPImpl(mixed, mockGetter)
		if err != nil || ip.String() != "2001:db8::2" {
			t.Fatalf("got %v, err=%v; want 2001:db8::2", ip, err)
		}
	})
}

func TestRound2Regressions(t *testing.T) {
	t.Run("Linux /proc/net/route sorts by metric", func(t *testing.T) {
		gwSlow := fmt.Sprintf("%08X", binary.NativeEndian.Uint32([]byte{10, 0, 0, 1}))
		gwFast := fmt.Sprintf("%08X", binary.NativeEndian.Uint32([]byte{192, 168, 1, 1}))
		table := []byte(fmt.Sprintf(
			"Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n"+
				"eth1\t00000000\t%s\t0003\t0\t0\t500\t00000000\t0\t0\t0\n"+
				"eth0\t00000000\t%s\t0003\t0\t0\t100\t00000000\t0\t0\t0\n",
			gwSlow, gwFast,
		))
		ips, err := parseLinuxGatewayIPs(table)
		if err != nil || len(ips) != 2 || ips[0].String() != "192.168.1.1" || ips[1].String() != "10.0.0.1" {
			t.Fatalf("got %v, err=%v; want [192.168.1.1 10.0.0.1]", ips, err)
		}
	})

	t.Run("Windows IPv6 does not abort on gateways ending in :: and skips WAN Miniport (IPv6)", func(t *testing.T) {
		table := []byte(`
===========================================================================
Interface List
 22...........................WAN Miniport (IPv6)
===========================================================================
IPv6 Route Table
===========================================================================
Active Routes:
 If Metric Network Destination      Gateway
  5     10  ::/0                    2001:db8::
  6     20  ::/0                    fe80::1
  7     30  ::/0                    ::
===========================================================================
Persistent Routes:
  8      1  ::/0                    fe80::dead
`)
		ips, err := parseWindowsIPv6GatewayIPs(table)
		if err != nil || len(ips) != 2 || ips[0].String() != "2001:db8::" || ips[1].String() != "fe80::1" {
			t.Fatalf("got %v, err=%v; want [2001:db8:: fe80::1]", ips, err)
		}
	})

	t.Run("Windows IPv6 garbage returns ErrCantParse and IPv6-only IPv4 returns ErrNoGateway", func(t *testing.T) {
		_, err := parseWindowsIPv6GatewayIPs([]byte("completely garbage output"))
		var cp *ErrCantParse
		if !errors.As(err, &cp) {
			t.Fatalf("got err=%v (%T), want *ErrCantParse", err, err)
		}

		ipv6Only := []byte(`
===========================================================================
Interface List
  1 ........................... Loopback
===========================================================================
IPv6 Route Table
===========================================================================
Active Routes:
 If Metric Network Destination      Gateway
 12    281  ::/0                    fe80::1
===========================================================================
`)
		_, err = parseWindowsGatewayIPs(ipv6Only)
		var noGW *ErrNoGateway
		if !errors.As(err, &noGW) {
			t.Fatalf("got err=%v (%T), want *ErrNoGateway", err, err)
		}
	})

	t.Run("Windows IPv6 propagates Addrs error instead of falling through", func(t *testing.T) {
		table := []byte(`
===========================================================================
IPv6 Route Table
===========================================================================
Active Routes:
 If Metric Network Destination      Gateway
  8     10  ::/0                    fe80::1
 12    200  ::/0                    fe80::2
===========================================================================
`)
		boom := errors.New("boom")
		mockGetter := newMockinterfaceGetter(t)
		mockGetter.On("InterfaceByIndex", 8).Return(&net.Interface{Index: 8, Name: "eth0"}, nil)
		mockGetter.On("Addrs", mock.AnythingOfType("*net.Interface")).Return(nil, boom)

		_, err := parseWindowsIPv6InterfaceIPImpl(table, mockGetter)
		if !errors.Is(err, boom) {
			t.Fatalf("got err=%v, want boom", err)
		}
	})
}
