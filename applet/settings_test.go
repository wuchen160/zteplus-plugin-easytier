package applet

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmptyListsMarshalAsArrays(t *testing.T) {
	raw, err := json.Marshal(viewOf(DefaultSettings()))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`"peers":null`, `"proxy_cidrs":null`, `"exit_nodes":null`} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("empty list serialized as null (%s): %s", bad, raw)
		}
	}
}

func TestRenderTOMLContainsExpectedSections(t *testing.T) {
	s := DefaultSettings()
	s.NetworkName = "home"
	s.NetworkSecret = `s3cr"et`
	s.IPv4 = "10.126.126.10/24"
	s.Peers = []string{"udp://public.easytier.top:11010"}
	s.ProxyCIDRs = []string{"192.168.5.0/24"}
	s.EnableExitNode = true

	out := RenderTOML(s)
	for _, want := range []string{
		`hostname = "zteplus-easytier"`,
		`ipv4 = "10.126.126.10/24"`,
		"[network_identity]",
		`network_name = "home"`,
		`network_secret = "s3cr\"et"`,
		"[[peer]]",
		`uri = "udp://public.easytier.top:11010"`,
		"[[proxy_network]]",
		`cidr = "192.168.5.0/24"`,
		"dev_name = \"easytier0\"",
		"enable_exit_node = true",
		"accept_dns = false",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("RenderTOML missing %q\n%s", want, out)
		}
	}
}

func TestRenderNetEnv(t *testing.T) {
	s := DefaultSettings()
	s.IPv4 = "10.126.126.10/24"
	got := RenderNetEnv(s, "192.168.5.0/24")
	for _, want := range []string{
		"VIRTUAL_CIDR=10.126.126.0/24\n",
		"LAN_CIDR=192.168.5.0/24\n",
		"DEV_NAME=easytier0\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("RenderNetEnv missing %q\n%s", want, got)
		}
	}
}

func TestValidateSettings(t *testing.T) {
	base := DefaultSettings()
	base.NetworkName = "home"
	base.NetworkSecret = "secret"
	base.IPv4 = "10.126.126.10/24"
	if err := validateSettings(base); err != nil {
		t.Fatalf("baseline settings should validate: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Settings)
	}{
		{"missing network name", func(s *Settings) { s.NetworkName = "" }},
		{"missing secret", func(s *Settings) { s.NetworkSecret = "" }},
		{"ipv4 without prefix", func(s *Settings) { s.IPv4 = "10.0.0.1" }},
		{"ipv4 is ipv6", func(s *Settings) { s.IPv4 = "fd00::1/64" }},
		{"bad peer", func(s *Settings) { s.Peers = []string{"not a url"} }},
		{"bad listener", func(s *Settings) { s.Listeners = []string{"udp://"} }},
		{"proxy default route", func(s *Settings) { s.ProxyCIDRs = []string{"0.0.0.0/0"} }},
		{"proxy ipv6", func(s *Settings) { s.ProxyCIDRs = []string{"fd00::/64"} }},
		{"bad exit node", func(s *Settings) { s.ExitNodes = []string{"not-an-ip"} }},
		{"bad mtu", func(s *Settings) { s.MTU = 100 }},
	}
	for _, tc := range cases {
		s := base
		tc.mutate(&s)
		if err := validateSettings(s); err == nil {
			t.Errorf("%s: expected validation error", tc.name)
		}
	}
}

func TestDHCPConfig(t *testing.T) {
	s := DefaultSettings()
	s.NetworkName = "home"
	s.NetworkSecret = "secret"
	s.DHCP = true
	s.IPv4 = ""
	if err := validateSettings(s); err != nil {
		t.Fatalf("dhcp settings should validate without static ipv4: %v", err)
	}
	out := RenderTOML(s)
	if !strings.Contains(out, "dhcp = true\n") {
		t.Fatalf("RenderTOML missing dhcp flag:\n%s", out)
	}
	if strings.Contains(out, "ipv4 = ") {
		t.Fatalf("RenderTOML should not emit static ipv4 in DHCP mode:\n%s", out)
	}
	env := RenderNetEnv(s, "192.168.5.0/24")
	if !strings.Contains(env, "VIRTUAL_CIDR=\n") {
		t.Fatalf("unexpected net.env for DHCP:\n%s", env)
	}
	s.DHCP = false
	if err := validateSettings(s); err == nil {
		t.Fatalf("empty ipv4 without DHCP should still fail validation")
	}
}

func TestStoreKeepsExistingSecretWhenBlank(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, "192.168.5.1")
	if err != nil {
		t.Fatal(err)
	}
	in := DefaultSettings()
	in.NetworkName = "home"
	in.NetworkSecret = "topsecret"
	in.IPv4 = "10.126.126.10/24"
	saved, err := st.Save(in)
	if err != nil {
		t.Fatal(err)
	}
	if saved.NetworkSecret != "topsecret" {
		t.Fatalf("secret not saved")
	}
	next := saved
	next.NetworkSecret = ""
	next.Hostname = "renamed"
	again, err := st.Save(next)
	if err != nil {
		t.Fatal(err)
	}
	if again.NetworkSecret != "topsecret" {
		t.Fatalf("blank secret should keep existing value, got %q", again.NetworkSecret)
	}
	if again.Hostname != "renamed" {
		t.Fatalf("hostname not updated: %q", again.Hostname)
	}
	view := viewOf(again)
	if view.NetworkSecret != "" || !view.NetworkSecretSet {
		t.Fatalf("settings view must hide secret and report it as set")
	}
}
