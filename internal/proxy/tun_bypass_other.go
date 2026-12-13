//go:build !windows

package proxy

import "net"

func detectTunBypass() TunBypassDecision {
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) == 0 {
		return TunBypassDecision{}
	}
	var adapters []OutboundAdapter
	hasFakeIP := false
	for _, iface := range ifaces {
		up := iface.Flags&net.FlagUp != 0
		if !up || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		var ip4s []string
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			if ip4 := ip.To4(); ip4 != nil {
				ip4s = append(ip4s, ip4.String())
				if isFakeIPString(ip4.String()) {
					hasFakeIP = true
				}
			}
		}
		adapters = append(adapters, OutboundAdapter{
			Index:     uint32(iface.Index),
			Name:      iface.Name,
			Up:        up,
			IPv4Addrs: ip4s,
		})
	}
	if !hasFakeIP {
		return TunBypassDecision{}
	}
	// On non-Windows hosts (e.g. macOS/Linux desktop running Clash Verge TUN),
	// only trigger when a 198.18.0.0/15 Fake-IP TUN interface is explicitly present.
	var routes []DefaultRouteEntry
	for _, a := range adapters {
		if adapterHasFakeIPRange(a) {
			routes = append(routes, DefaultRouteEntry{IfIndex: a.Index, RouteMetric: 0})
		} else if isLikelyPhysicalEgressAdapter(a) {
			routes = append(routes, DefaultRouteEntry{IfIndex: a.Index, RouteMetric: 100})
		}
	}
	return selectOutboundInterfaceForTunBypass(adapters, routes)
}
