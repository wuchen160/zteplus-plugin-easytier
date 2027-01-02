package applet

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// DefaultAdminPort is only a fallback for local runs; the host injects
	// RPKG_ADMIN_PORT because the manifest uses web_ui.auto_port.
	DefaultAdminPort = "9118"
	// DefaultDevName is the kernel TUN device name written to EasyTier flags.dev_name.
	DefaultDevName = "easytier0"
)

// Settings is the persisted user configuration (data/settings.json).
// Field names mirror the JSON used by the web UI and the Go controller.
type Settings struct {
	InstanceName   string   `json:"instance_name"`
	Hostname       string   `json:"hostname"`
	NetworkName    string   `json:"network_name"`
	NetworkSecret  string   `json:"network_secret"`
	IPv4           string   `json:"ipv4"`
	DHCP           bool     `json:"dhcp"`
	Peers          []string `json:"peers"`
	Listeners      []string `json:"listeners"`
	ProxyCIDRs     []string `json:"proxy_cidrs"`
	EnableExitNode bool     `json:"enable_exit_node"`
	ExitNodes      []string `json:"exit_nodes"`
	MTU            int      `json:"mtu"`
	PrivateMode    bool     `json:"private_mode"`
	LatencyFirst   bool     `json:"latency_first"`
	DisableP2P     bool     `json:"disable_p2p"`
}

// DefaultSettings returns the baseline used when no settings.json exists.
func DefaultSettings() Settings {
	return Settings{
		InstanceName: "default",
		Hostname:     "zteplus-easytier",
		Listeners:    []string{"tcp://0.0.0.0:11010", "udp://0.0.0.0:11010"},
		Peers:        []string{},
		ProxyCIDRs:   []string{},
		ExitNodes:    []string{},
		MTU:          1380,
	}
}

func cloneSettings(in Settings) Settings {
	out := in
	out.Peers = append([]string{}, in.Peers...)
	out.Listeners = append([]string{}, in.Listeners...)
	out.ProxyCIDRs = append([]string{}, in.ProxyCIDRs...)
	out.ExitNodes = append([]string{}, in.ExitNodes...)
	return out
}

// splitList accepts comma/newline/space separated user input and deduplicates it.
func splitList(raw []string) []string {
	seen := map[string]struct{}{}
	out := []string{}
	for _, item := range raw {
		parts := strings.FieldsFunc(item, func(r rune) bool {
			return r == '\n' || r == '\r' || r == ',' || r == ' ' || r == '\t'
		})
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

func normalizeSettings(in Settings) Settings {
	d := DefaultSettings()
	out := cloneSettings(in)
	out.InstanceName = strings.TrimSpace(out.InstanceName)
	if out.InstanceName == "" {
		out.InstanceName = d.InstanceName
	}
	out.Hostname = strings.TrimSpace(out.Hostname)
	if out.Hostname == "" {
		out.Hostname = d.Hostname
	}
	out.NetworkName = strings.TrimSpace(out.NetworkName)
	out.NetworkSecret = strings.TrimSpace(out.NetworkSecret)
	out.IPv4 = strings.TrimSpace(out.IPv4)
	out.Peers = splitList(out.Peers)
	out.Listeners = splitList(out.Listeners)
	if len(out.Listeners) == 0 {
		out.Listeners = d.Listeners
	}
	out.ProxyCIDRs = splitList(out.ProxyCIDRs)
	out.ExitNodes = splitList(out.ExitNodes)
	if out.MTU == 0 {
		out.MTU = d.MTU
	}
	return out
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isHostToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

// validateSettings enforces the minimum needed for a safe EasyTier start.
func validateSettings(s Settings) error {
	if s.NetworkName == "" {
		return errors.New("网络名称不能为空")
	}
	if len(s.NetworkName) > 128 || hasControlChar(s.NetworkName) {
		return errors.New("网络名称过长或包含控制字符")
	}
	if s.NetworkSecret == "" {
		return errors.New("网络密钥不能为空（需与对端保持一致）")
	}
	if len(s.NetworkSecret) > 256 || hasControlChar(s.NetworkSecret) {
		return errors.New("网络密钥过长或包含控制字符")
	}
	if !isHostToken(s.InstanceName) || len(s.InstanceName) > 63 {
		return errors.New("实例名称仅允许字母、数字、点、短横线和下划线（最长 63 字节）")
	}
	if !isHostToken(s.Hostname) || len(s.Hostname) > 63 {
		return errors.New("设备名称仅允许字母、数字、点、短横线和下划线（最长 63 字节）")
	}
	if s.DHCP {
		// EasyTier DHCP (`dhcp = true`) assigns the virtual IPv4 from the
		// network pool; a static address is neither required nor used.
	} else {
		ip, _, err := net.ParseCIDR(s.IPv4)
		if err != nil || ip == nil || ip.To4() == nil {
			return fmt.Errorf("虚拟 IPv4 地址（CIDR，如 10.126.126.10/24）无效：%q（或勾选 DHCP 自动获取）", s.IPv4)
		}
	}
	for _, p := range s.Peers {
		u, err := url.Parse(p)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("节点地址无效：%q（例：udp://public.easytier.top:11010）", p)
		}
	}
	for _, l := range s.Listeners {
		u, err := url.Parse(l)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("监听地址无效：%q（例：udp://0.0.0.0:11010）", l)
		}
	}
	for _, c := range s.ProxyCIDRs {
		ip, ipnet, err := net.ParseCIDR(c)
		if err != nil || ip == nil || ip.To4() == nil || ipnet == nil {
			return fmt.Errorf("子网代理 CIDR 无效（仅支持 IPv4）：%q", c)
		}
		ones, _ := ipnet.Mask.Size()
		if ones < 1 {
			return fmt.Errorf("子网代理 CIDR 不能是 0.0.0.0/0：%q", c)
		}
	}
	for _, e := range s.ExitNodes {
		if net.ParseIP(e) == nil {
			return fmt.Errorf("出口节点 IP 无效：%q", e)
		}
	}
	if s.MTU < 576 || s.MTU > 1500 {
		return errors.New("MTU 需在 576–1500 之间")
	}
	return nil
}

// Store keeps settings.json in RPKG_DATA_DIR (0600, atomic replace).
type Store struct {
	path  string
	lanIP string
	mu    sync.RWMutex
	cur   Settings
}

func NewStore(dataDir, lanIP string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	s := &Store{
		path:  filepath.Join(dataDir, "settings.json"),
		lanIP: strings.TrimSpace(lanIP),
		cur:   DefaultSettings(),
	}
	raw, err := os.ReadFile(s.path)
	switch {
	case err == nil:
		var loaded Settings
		if json.Unmarshal(raw, &loaded) == nil {
			s.cur = normalizeSettings(loaded)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	return s, nil
}

func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneSettings(s.cur)
}

// LANCIDR assumes a /24 home LAN, matching ZTE factory defaults (192.168.5.0/24).
func (s *Store) LANCIDR() string { return lanCIDRFromIP(s.lanIP) }

// Save validates and persists settings. A blank network_secret keeps the stored one.
func (s *Store) Save(in Settings) (Settings, error) {
	cur := s.Get()
	next := normalizeSettings(in)
	if next.NetworkSecret == "" {
		next.NetworkSecret = cur.NetworkSecret
	}
	if err := validateSettings(next); err != nil {
		return Settings{}, err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return Settings{}, err
	}
	data = append(data, '\n')
	if err := writeFileAtomic(s.path, data, 0600); err != nil {
		return Settings{}, err
	}
	s.mu.Lock()
	s.cur = cloneSettings(next)
	s.mu.Unlock()
	return cloneSettings(next), nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	_ = os.Chmod(tmp, perm)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func lanCIDRFromIP(lanIP string) string {
	ip := net.ParseIP(lanIP)
	if ip == nil || ip.To4() == nil {
		return ""
	}
	ip4 := ip.To4()
	return fmt.Sprintf("%d.%d.%d.0/24", ip4[0], ip4[1], ip4[2])
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
