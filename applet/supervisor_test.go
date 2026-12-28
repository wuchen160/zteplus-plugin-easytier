package applet

import "testing"

func TestCoreArgsAdaptToMini(t *testing.T) {
	store, err := NewStore(t.TempDir(), "192.168.5.1")
	if err != nil {
		t.Fatal(err)
	}
	s := NewSupervisor("core", t.TempDir(), store)

	got := s.coreArgs("/tmp/easytier.toml")
	if len(got) != 6 || got[0] != "-c" || got[1] != "/tmp/easytier.toml" {
		t.Fatalf("full core args unexpected: %v", got)
	}

	s.mu.Lock()
	s.isMini = true
	s.mu.Unlock()
	got = s.coreArgs("/tmp/easytier.toml")
	if len(got) != 2 || got[0] != "-c" || got[1] != "/tmp/easytier.toml" {
		t.Fatalf("mini core must only receive -c <config>, got: %v", got)
	}
}

func TestLogBufferKeepsTail(t *testing.T) {
	lb := &logBuffer{max: 8}
	_, _ = lb.Write([]byte("12345"))
	_, _ = lb.Write([]byte("67890"))
	if got := lb.String(); got != "34567890" {
		t.Fatalf("logBuffer tail = %q", got)
	}
}
