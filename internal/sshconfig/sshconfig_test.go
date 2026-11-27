package sshconfig

import (
	"path/filepath"
	"testing"
)

func TestParse(t *testing.T) {
	cfg := `
# a comment
Host *
    ServerAliveInterval 60

Host prod prod2
    HostName 10.0.0.5
    User deploy
    Port 2222

Host jump !excluded
    HostName bastion.example.com
    User admin

Host dev
HostName dev.local # trailing comment

HostKeyAlgorithms=+ssh-rsa
Host "quoted"
    HostName q.example
`
	hosts := Parse(cfg)
	if len(hosts) != 4 {
		t.Fatalf("hosts = %+v", hosts)
	}
	if h := hosts[0]; h.Alias != "prod" || h.HostName != "10.0.0.5" || h.User != "deploy" || h.Port != "2222" {
		t.Fatalf("prod = %+v", h)
	}
	if h := hosts[1]; h.Alias != "jump" || h.HostName != "bastion.example.com" || h.User != "admin" {
		t.Fatalf("jump = %+v", h)
	}
	if h := hosts[2]; h.Alias != "dev" || h.HostName != "dev.local" {
		t.Fatalf("dev = %+v", h)
	}
	if h := hosts[3]; h.Alias != "quoted" || h.HostName != "q.example" {
		t.Fatalf("quoted = %+v", h)
	}
}

func TestParseTarget(t *testing.T) {
	cases := []struct {
		in         string
		spec, port string
		ok         bool
	}{
		{"host", "host", "", true},
		{"user@host", "user@host", "", true},
		{"user@host:2222", "user@host", "2222", true},
		{"host:22", "host", "22", true},
		{"  deploy@10.0.0.5:2200  ", "deploy@10.0.0.5", "2200", true},
		{"[::1]:2222", "[::1]", "2222", true},
		{"[::1]", "[::1]", "", true},
		{"::1", "::1", "", true},        // bare IPv6 keeps its colons
		{"host:abc", "host:abc", "", true}, // non-numeric colon stays in the spec
		{"", "", "", false},
		{"host:0", "", "", false},       // port 0 is no port
		{"host:99999", "", "", false},   // out of range → also not a spec
		{"user@", "", "", false},
		{"-l user", "", "", false},
		{"a b", "", "", false},
	}
	for _, c := range cases {
		spec, port, ok := ParseTarget(c.in)
		if spec != c.spec || port != c.port || ok != c.ok {
			t.Errorf("ParseTarget(%q) = %q,%q,%v want %q,%q,%v", c.in, spec, port, ok, c.spec, c.port, c.ok)
		}
	}
}

func TestAppendHost(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".ssh", "config") // dir doesn't exist yet
	wrote, err := AppendHost(cfg, Host{Alias: "prod", User: "deploy", Port: "2222"})
	if err != nil || !wrote {
		t.Fatalf("AppendHost = %v,%v", wrote, err)
	}
	hosts := Hosts(cfg)
	if len(hosts) != 1 || hosts[0].Alias != "prod" || hosts[0].User != "deploy" || hosts[0].Port != "2222" {
		t.Fatalf("round-trip = %+v", hosts)
	}
	// A second append of the same alias is a no-op — existing wins.
	wrote, err = AppendHost(cfg, Host{Alias: "prod", User: "other"})
	if err != nil || wrote {
		t.Fatalf("duplicate AppendHost = %v,%v", wrote, err)
	}
	if hosts := Hosts(cfg); len(hosts) != 1 || hosts[0].User != "deploy" {
		t.Fatalf("alias clobbered: %+v", hosts)
	}
}

func TestLabel(t *testing.T) {
	h := Host{Alias: "prod", HostName: "10.0.0.5", User: "deploy"}
	if h.Label() != "prod (deploy@10.0.0.5)" {
		t.Fatalf("label = %q", h.Label())
	}
	h2 := Host{Alias: "dev", HostName: "dev"}
	if h2.Label() != "dev" {
		t.Fatalf("same-name label = %q", h2.Label())
	}
}
