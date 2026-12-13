package proxy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSelectOutboundInterfaceForTunBypass_WindowsClashVergeMeta(t *testing.T) {
	// Mirrors the exact real-world Windows environment with Clash Verge TUN (Meta 198.18.0.1),
	// Tailscale, WSL Hyper-V virtual switch, disconnected USB Wi-Fi (WLAN 2), and active Wi-Fi (WLAN).
	adapters := []OutboundAdapter{
		{
			Index:        62,
			Name:         "Meta",
			Description:  "Meta Tunnel",
			IfType:       ifTypePropVirtual,
			Up:           true,
			Metric:       0,
			IPv4Addrs:    []string{"198.18.0.1"},
			IPv4Gateways: []string{"198.18.0.2"},
		},
		{
			Index:        33,
			Name:         "Tailscale",
			Description:  "Tailscale Tunnel",
			IfType:       ifTypePropVirtual,
			Up:           true,
			Metric:       5,
			IPv4Addrs:    []string{"169.254.83.107"},
			IPv4Gateways: nil,
		},
		{
			Index:        58,
			Name:         "vEthernet (WSL (Hyper-V firewall))",
			Description:  "Hyper-V Virtual Ethernet Adapter",
			IfType:       ifTypeEthernetCSMACD,
			Up:           true,
			Metric:       5000,
			IPv4Addrs:    []string{"192.168.0.1"},
			IPv4Gateways: nil,
		},
		{
			Index:        21,
			Name:         "WLAN 2",
			Description:  "Realtek 8811CU Wireless LAN 802.11ac USB NIC",
			IfType:       ifTypeIEEE80211,
			Up:           false, // disconnected! must not be chosen
			Metric:       35,
			IPv4Addrs:    []string{"192.168.0.206"},
			IPv4Gateways: []string{"192.168.0.1"},
		},
		{
			Index:        23,
			Name:         "WLAN",
			Description:  "Intel(R) Wi-Fi 6E AX210 160MHz",
			IfType:       ifTypeIEEE80211,
			Up:           true,
			Metric:       40,
			IPv4Addrs:    []string{"192.168.0.103"},
			IPv4Gateways: []string{"192.168.0.1"},
		},
	}
	routes := []DefaultRouteEntry{
		{IfIndex: 62, NextHop: "198.18.0.2", RouteMetric: 0},
		{IfIndex: 21, NextHop: "192.168.0.1", RouteMetric: 0},
		{IfIndex: 23, NextHop: "192.168.0.1", RouteMetric: 0},
	}

	got := selectOutboundInterfaceForTunBypass(adapters, routes)
	if !got.Active {
		t.Fatalf("expected TUN bypass to be active, got %+v", got)
	}
	if got.TunInterface != "Meta" {
		t.Fatalf("TunInterface = %q, want %q", got.TunInterface, "Meta")
	}
	if got.OutboundIface != "WLAN" {
		t.Fatalf("OutboundIface = %q, want %q", got.OutboundIface, "WLAN")
	}
}

func TestSelectOutboundInterfaceForTunBypass_NoTunActive(t *testing.T) {
	// Physical NIC + non-default-route Tailscale + WSL virtual NIC -> must NOT activate TUN bypass.
	adapters := []OutboundAdapter{
		{
			Index:        4,
			Name:         "以太网",
			Description:  "Realtek PCIe GbE Family Controller",
			IfType:       ifTypeEthernetCSMACD,
			Up:           true,
			Metric:       25,
			IPv4Addrs:    []string{"192.168.1.100"},
			IPv4Gateways: []string{"192.168.1.1"},
		},
		{
			Index:     33,
			Name:      "Tailscale",
			IfType:    ifTypePropVirtual,
			Up:        true,
			Metric:    5,
			IPv4Addrs: []string{"100.100.1.2"},
		},
		{
			Index:       58,
			Name:        "vEthernet (WSL)",
			Description: "Hyper-V Virtual Ethernet Adapter",
			IfType:      ifTypeEthernetCSMACD,
			Up:          true,
			Metric:      5000,
			IPv4Addrs:   []string{"172.24.0.1"},
		},
	}
	routes := []DefaultRouteEntry{
		{IfIndex: 4, NextHop: "192.168.1.1", RouteMetric: 25},
	}

	got := selectOutboundInterfaceForTunBypass(adapters, routes)
	if got.Active || got.OutboundIface != "" {
		t.Fatalf("expected no TUN bypass when only physical default route exists, got %+v", got)
	}
}

func TestSelectOutboundInterfaceForTunBypass_PrefersLowerMetricEthernetOverWiFi(t *testing.T) {
	adapters := []OutboundAdapter{
		{
			Index:        62,
			Name:         "Meta",
			Description:  "Meta Tunnel",
			IfType:       ifTypePropVirtual,
			Up:           true,
			Metric:       0,
			IPv4Addrs:    []string{"198.18.0.1"},
			IPv4Gateways: []string{"198.18.0.2"},
		},
		{
			Index:        23,
			Name:         "WLAN",
			Description:  "Intel Wi-Fi",
			IfType:       ifTypeIEEE80211,
			Up:           true,
			Metric:       40,
			IPv4Addrs:    []string{"192.168.0.103"},
			IPv4Gateways: []string{"192.168.0.1"},
		},
		{
			Index:        4,
			Name:         "以太网",
			Description:  "Intel Ethernet Controller",
			IfType:       ifTypeEthernetCSMACD,
			Up:           true,
			Metric:       25,
			IPv4Addrs:    []string{"192.168.0.101"},
			IPv4Gateways: []string{"192.168.0.1"},
		},
	}
	routes := []DefaultRouteEntry{
		{IfIndex: 62, NextHop: "198.18.0.2", RouteMetric: 0},
		{IfIndex: 23, NextHop: "192.168.0.1", RouteMetric: 0},
		{IfIndex: 4, NextHop: "192.168.0.1", RouteMetric: 0},
	}

	got := selectOutboundInterfaceForTunBypass(adapters, routes)
	if !got.Active || got.OutboundIface != "以太网" {
		t.Fatalf("expected wired Ethernet preferred over Wi-Fi, got %+v", got)
	}
}

func TestSyncClashSubscriptionInjectsAndDisablesTunBypass(t *testing.T) {
	origDetect := detectTunBypassFn
	t.Cleanup(func() { detectTunBypassFn = origDetect })

	sampleYAML := `
proxies:
  - { name: "🇺🇸 US 01", type: anytls, server: dynamic.example.com, port: 7000, password: "p", sni: "sni.example.com" }
`

	// 1. TUN active -> auto-inject interface-name + non-fake-ip dns + Auto-TUN-Bypass header
	detectTunBypassFn = func() TunBypassDecision {
		return TunBypassDecision{Active: true, TunInterface: "Meta", OutboundIface: "WLAN"}
	}
	cfgPath := filepath.Join(t.TempDir(), "mihomo.yaml")
	res, err := SyncClashSubscription(context.Background(), ClashSyncOptions{
		RawSubscription: sampleYAML,
		TargetProfile:   "vps",
		ConfigPath:      cfgPath,
		WriteConfig:     true,
		ReloadMihomo:    false,
	})
	if err != nil {
		t.Fatalf("SyncClashSubscription failed: %v", err)
	}
	if !res.TunBypassActive || res.InterfaceName != "WLAN" || !strings.Contains(res.TunBypassNotice, "Meta") {
		t.Fatalf("expected TUN bypass metadata, got %+v", res)
	}
	if !strings.Contains(res.GeneratedConfig, "interface-name: WLAN") {
		t.Fatalf("generated config missing interface-name: WLAN:\n%s", res.GeneratedConfig)
	}
	if !strings.Contains(res.GeneratedConfig, "proxy-server-nameserver:") || !strings.Contains(res.GeneratedConfig, "223.5.5.5") {
		t.Fatalf("generated config missing bypass dns block:\n%s", res.GeneratedConfig)
	}
	if !strings.Contains(res.GeneratedConfig, "# Auto-TUN-Bypass: interface=WLAN tun=Meta") {
		t.Fatalf("generated config missing Auto-TUN-Bypass header:\n%s", res.GeneratedConfig)
	}

	// 2. Explicit "none" -> disables TUN bypass even when TUN is active
	resDisabled, err := SyncClashSubscription(context.Background(), ClashSyncOptions{
		RawSubscription: sampleYAML,
		TargetProfile:   "vps",
		InterfaceName:   "none",
		WriteConfig:     false,
		ReloadMihomo:    false,
	})
	if err != nil {
		t.Fatalf("SyncClashSubscription(none) failed: %v", err)
	}
	if resDisabled.TunBypassActive || resDisabled.InterfaceName != "" {
		t.Fatalf("expected bypass disabled with InterfaceName=none, got %+v", resDisabled)
	}
	if strings.Contains(resDisabled.GeneratedConfig, "interface-name:") {
		t.Fatalf("expected no interface-name when disabled:\n%s", resDisabled.GeneratedConfig)
	}

	// 3. No TUN active -> no interface-name or dns injected
	detectTunBypassFn = func() TunBypassDecision { return TunBypassDecision{Active: false} }
	resClean, err := SyncClashSubscription(context.Background(), ClashSyncOptions{
		RawSubscription: sampleYAML,
		TargetProfile:   "vps",
		WriteConfig:     false,
		ReloadMihomo:    false,
	})
	if err != nil {
		t.Fatalf("SyncClashSubscription(no tun) failed: %v", err)
	}
	if resClean.TunBypassActive || resClean.InterfaceName != "" || strings.Contains(resClean.GeneratedConfig, "interface-name:") {
		t.Fatalf("expected clean config without TUN, got %+v\n%s", resClean, resClean.GeneratedConfig)
	}
}

func TestReconcileMihomoConfigForLaunchAdaptsGeneratedConfigAndLeavesCustomUntouched(t *testing.T) {
	origDetect := detectTunBypassFn
	t.Cleanup(func() { detectTunBypassFn = origDetect })

	dir := t.TempDir()
	genPath := filepath.Join(dir, "mihomo.yaml")
	legacyGenerated := `# Generated by ai-web-free Clash Multi-Port Pool Generator at 2026-12-13T21:58:57+08:00
# Profile: vps | Mapped Ports: 20001..20001 (1 nodes)
allow-lan: false
bind-address: 127.0.0.1
mode: rule
log-level: warning
ipv6: false
external-controller: 127.0.0.1:9090
proxies:
- name: 美国|01
  type: anytls
  server: dynamic.example.com
  port: 7000
  password: p
listeners:
- name: pool-in-20001
  type: mixed
  port: 20001
  listen: 127.0.0.1
  proxy: 美国|01
`
	if err := os.WriteFile(genPath, []byte(legacyGenerated), 0644); err != nil {
		t.Fatal(err)
	}

	// 1. TUN turns on -> legacy config gets interface-name: WLAN + dns + marker
	detectTunBypassFn = func() TunBypassDecision {
		return TunBypassDecision{Active: true, TunInterface: "Meta", OutboundIface: "WLAN"}
	}
	updated, err := ReconcileMihomoConfigForLaunch(genPath, "")
	if err != nil || !updated {
		t.Fatalf("ReconcileMihomoConfigForLaunch(TUN on) = (%v, %v), want (true, nil)", updated, err)
	}
	raw, _ := os.ReadFile(genPath)
	if !strings.Contains(string(raw), "interface-name: WLAN") || !strings.Contains(string(raw), "proxy-server-nameserver:") {
		t.Fatalf("expected WLAN & bypass dns reconciled into legacy config:\n%s", string(raw))
	}

	// 2. Idempotent when network unchanged
	updated, err = ReconcileMihomoConfigForLaunch(genPath, "")
	if err != nil || updated {
		t.Fatalf("expected second reconcile with unchanged network to be no-op, got (%v, %v)", updated, err)
	}

	// 3. NIC switches from Wi-Fi to Ethernet -> updates interface-name cleanly
	detectTunBypassFn = func() TunBypassDecision {
		return TunBypassDecision{Active: true, TunInterface: "Meta", OutboundIface: "以太网"}
	}
	updated, err = ReconcileMihomoConfigForLaunch(genPath, "")
	if err != nil || !updated {
		t.Fatalf("ReconcileMihomoConfigForLaunch(NIC change) = (%v, %v), want (true, nil)", updated, err)
	}
	raw, _ = os.ReadFile(genPath)
	if !strings.Contains(string(raw), "interface-name: 以太网") || strings.Contains(string(raw), "interface-name: WLAN") {
		t.Fatalf("expected interface-name switched to Ethernet:\n%s", string(raw))
	}

	// 4. TUN turns off -> removes stale auto-injected interface-name & dns
	detectTunBypassFn = func() TunBypassDecision { return TunBypassDecision{Active: false} }
	updated, err = ReconcileMihomoConfigForLaunch(genPath, "")
	if err != nil || !updated {
		t.Fatalf("ReconcileMihomoConfigForLaunch(TUN off) = (%v, %v), want (true, nil)", updated, err)
	}
	raw, _ = os.ReadFile(genPath)
	if strings.Contains(string(raw), "interface-name:") || strings.Contains(string(raw), "proxy-server-nameserver:") || strings.Contains(string(raw), mihomoAutoTunBypassPrefix) {
		t.Fatalf("expected auto-injected TUN bypass removed when TUN off:\n%s", string(raw))
	}

	// 5. Hand-crafted user config (no ai-web-free header) must never be modified
	customPath := filepath.Join(dir, "custom.yaml")
	customYAML := "mode: rule\nexternal-controller: 127.0.0.1:9090\n"
	if err := os.WriteFile(customPath, []byte(customYAML), 0644); err != nil {
		t.Fatal(err)
	}
	detectTunBypassFn = func() TunBypassDecision {
		return TunBypassDecision{Active: true, TunInterface: "Meta", OutboundIface: "WLAN"}
	}
	updated, err = ReconcileMihomoConfigForLaunch(customPath, "")
	if err != nil || updated {
		t.Fatalf("custom config should not be modified, got (%v, %v)", updated, err)
	}
	afterCustom, _ := os.ReadFile(customPath)
	if string(afterCustom) != customYAML {
		t.Fatalf("custom config was altered:\n%s", string(afterCustom))
	}
}

func TestMihomoLauncherReconcilesConfigBeforeStart(t *testing.T) {
	origDetect := detectTunBypassFn
	t.Cleanup(func() { detectTunBypassFn = origDetect })
	detectTunBypassFn = func() TunBypassDecision {
		return TunBypassDecision{Active: true, TunInterface: "Meta", OutboundIface: "WLAN"}
	}

	cfgPath := filepath.Join(t.TempDir(), "mihomo.yaml")
	initial := `# Generated by ai-web-free Clash Multi-Port Pool Generator at 2026-12-13T21:58:57+08:00
allow-lan: false
bind-address: 127.0.0.1
mode: rule
log-level: warning
ipv6: false
external-controller: 127.0.0.1:9090
proxies: []
listeners: []
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}

	running := false
	var starts atomic.Int32
	l := testLauncher(&running, &starts, nil)
	var seenBeforeStart string
	l.startProcess = func(_, _, cfg, _ string) (<-chan error, error) {
		starts.Add(1)
		b, _ := os.ReadFile(cfg)
		seenBeforeStart = string(b)
		running = true
		return nil, nil
	}

	st := l.Start(context.Background(), "http://127.0.0.1:9090", "", cfgPath, "first")
	if st.State != MihomoLaunchStarting || starts.Load() != 1 {
		t.Fatalf("expected launch to start once, got %+v starts=%d", st, starts.Load())
	}
	if !strings.Contains(seenBeforeStart, "interface-name: WLAN") {
		t.Fatalf("expected launcher to reconcile interface-name before spawning mihomo:\n%s", seenBeforeStart)
	}
}
