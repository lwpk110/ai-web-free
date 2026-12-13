//go:build windows

package proxy

import (
	"net"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIPHelper           = syscall.NewLazyDLL("iphlpapi.dll")
	procGetIPForwardTable = modIPHelper.NewProc("GetIpForwardTable")
)

type mibIPForwardRow struct {
	ForwardDest      uint32
	ForwardMask      uint32
	ForwardPolicy    uint32
	ForwardNextHop   uint32
	ForwardIfIndex   uint32
	ForwardType      uint32
	ForwardProto     uint32
	ForwardAge       uint32
	ForwardNextHopAS uint32
	ForwardMetric1   int32
	ForwardMetric2   int32
	ForwardMetric3   int32
	ForwardMetric4   int32
	ForwardMetric5   int32
}

func detectTunBypass() TunBypassDecision {
	adapters, err := listWindowsOutboundAdapters()
	if err != nil || len(adapters) == 0 {
		return TunBypassDecision{}
	}
	routes, _ := listWindowsIPv4DefaultRoutes()
	return selectOutboundInterfaceForTunBypass(adapters, routes)
}

func listWindowsOutboundAdapters() ([]OutboundAdapter, error) {
	flags := uint32(windows.GAA_FLAG_INCLUDE_GATEWAYS | windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST)
	size := uint32(16 * 1024)
	var buf []byte
	for i := 0; i < 3; i++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_INET, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil, err
		}
	}

	var out []OutboundAdapter
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		name := windows.UTF16PtrToString(aa.FriendlyName)
		desc := windows.UTF16PtrToString(aa.Description)
		var addrs []string
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			if ip := ua.Address.IP(); ip != nil {
				if ip4 := ip.To4(); ip4 != nil {
					addrs = append(addrs, ip4.String())
				}
			}
		}
		var gateways []string
		for ga := aa.FirstGatewayAddress; ga != nil; ga = ga.Next {
			if ip := ga.Address.IP(); ip != nil {
				if ip4 := ip.To4(); ip4 != nil {
					gateways = append(gateways, ip4.String())
				}
			}
		}
		out = append(out, OutboundAdapter{
			Index:        aa.IfIndex,
			Name:         name,
			Description:  desc,
			IfType:       aa.IfType,
			Up:           aa.OperStatus == windows.IfOperStatusUp,
			Metric:       aa.Ipv4Metric,
			IPv4Addrs:    addrs,
			IPv4Gateways: gateways,
		})
	}
	return out, nil
}

func listWindowsIPv4DefaultRoutes() ([]DefaultRouteEntry, error) {
	if err := procGetIPForwardTable.Find(); err != nil {
		return nil, err
	}
	size := uint32(16 * 1024)
	var buf []byte
	for i := 0; i < 3; i++ {
		buf = make([]byte, size)
		r1, _, _ := procGetIPForwardTable.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
			0,
		)
		if r1 == 0 {
			break
		}
		if r1 != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			return nil, syscall.Errno(r1)
		}
	}
	if len(buf) < 4 {
		return nil, nil
	}
	numEntries := *(*uint32)(unsafe.Pointer(&buf[0]))
	rowSize := unsafe.Sizeof(mibIPForwardRow{})
	maxEntries := uint32((uintptr(len(buf)) - 4) / rowSize)
	if numEntries > maxEntries {
		numEntries = maxEntries
	}

	var routes []DefaultRouteEntry
	base := unsafe.Add(unsafe.Pointer(&buf[0]), 4)
	for i := uint32(0); i < numEntries; i++ {
		row := (*mibIPForwardRow)(unsafe.Add(base, uintptr(i)*rowSize))
		if row.ForwardDest != 0 || row.ForwardMask != 0 {
			continue
		}
		nh := net.IPv4(
			byte(row.ForwardNextHop),
			byte(row.ForwardNextHop>>8),
			byte(row.ForwardNextHop>>16),
			byte(row.ForwardNextHop>>24),
		).String()
		metric := uint32(0)
		if row.ForwardMetric1 > 0 {
			metric = uint32(row.ForwardMetric1)
		}
		routes = append(routes, DefaultRouteEntry{
			IfIndex:     row.ForwardIfIndex,
			NextHop:     nh,
			RouteMetric: metric,
		})
	}
	return routes, nil
}
