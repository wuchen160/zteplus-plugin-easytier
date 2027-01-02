package applet

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

func tomlStringArray(items []string) string {
	quoted := make([]string, 0, len(items))
	for _, it := range items {
		quoted = append(quoted, strconv.Quote(it))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// RenderTOML renders the EasyTier v2 TOML configuration from Settings.
// Schema reference: easytier-core/src/config/toml.rs (Config struct) and
// easytier-proto/proto/common.proto (Flags message) at EasyTier v2.7.2.
func RenderTOML(s Settings) string {
	var b strings.Builder
	fmt.Fprintf(&b, "instance_name = %s\n", strconv.Quote(s.InstanceName))
	fmt.Fprintf(&b, "hostname = %s\n", strconv.Quote(s.Hostname))
	if s.DHCP {
		// EasyTier v2 config: `dhcp = true` asks the network to assign the
		// virtual IPv4; static `ipv4` is ignored by the core when dhcp is on.
		b.WriteString("dhcp = true\n")
	} else {
		fmt.Fprintf(&b, "ipv4 = %s\n", strconv.Quote(s.IPv4))
	}
	fmt.Fprintf(&b, "listeners = %s\n", tomlStringArray(s.Listeners))
	if len(s.ExitNodes) > 0 {
		fmt.Fprintf(&b, "exit_nodes = %s\n", tomlStringArray(s.ExitNodes))
	}

	b.WriteString("\n[network_identity]\n")
	fmt.Fprintf(&b, "network_name = %s\n", strconv.Quote(s.NetworkName))
	fmt.Fprintf(&b, "network_secret = %s\n", strconv.Quote(s.NetworkSecret))

	for _, p := range s.Peers {
		b.WriteString("\n[[peer]]\n")
		fmt.Fprintf(&b, "uri = %s\n", strconv.Quote(p))
	}
	for _, c := range s.ProxyCIDRs {
		b.WriteString("\n[[proxy_network]]\n")
		fmt.Fprintf(&b, "cidr = %s\n", strconv.Quote(c))
	}

	b.WriteString("\n[flags]\n")
	fmt.Fprintf(&b, "dev_name = %s\n", strconv.Quote(DefaultDevName))
	fmt.Fprintf(&b, "mtu = %d\n", s.MTU)
	fmt.Fprintf(&b, "enable_exit_node = %t\n", s.EnableExitNode)
	fmt.Fprintf(&b, "private_mode = %t\n", s.PrivateMode)
	fmt.Fprintf(&b, "latency_first = %t\n", s.LatencyFirst)
	fmt.Fprintf(&b, "disable_p2p = %t\n", s.DisableP2P)
	// ZTEPlus owns DNS on :1054; never let EasyTier rewrite /etc/resolv.conf.
	b.WriteString("no_tun = false\n")
	b.WriteString("accept_dns = false\n")
	return b.String()
}

func networkCIDR(hostCIDR string) string {
	_, ipnet, err := net.ParseCIDR(hostCIDR)
	if err != nil {
		return ""
	}
	return ipnet.String()
}

// RenderNetEnv publishes read-only data for net_up.sh / net_down.sh hooks.
// In DHCP mode the virtual subnet is unknown at render time, so VIRTUAL_CIDR
// stays empty and net_up.sh skips the virtual-peer MASQUERADE rule.
func RenderNetEnv(s Settings, lanCIDR string) string {
	virtualCIDR := ""
	if !s.DHCP {
		virtualCIDR = networkCIDR(s.IPv4)
	}
	return "VIRTUAL_CIDR=" + virtualCIDR + "\n" +
		"LAN_CIDR=" + lanCIDR + "\n" +
		"DEV_NAME=" + DefaultDevName + "\n"
}
