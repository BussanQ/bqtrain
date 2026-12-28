package gateway

import (
	"net"
	"strings"
	"testing"
)

func TestDesktopPort(t *testing.T) {
	for _, bad := range []int{-1, 80, 1023, 2049, 6000, 6667, 10080, 65516, 65536} {
		if CheckPort(bad) == nil {
			t.Fatal(bad)
		}
	}
	reserved, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer reserved.Close()
	port := reserved.Addr().(*net.TCPAddr).Port
	if CheckPort(port) != nil {
		t.Skip("ephemeral port outside supported range")
	}
	g, err := OpenLocalAt(nil, port)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	a, err := net.ResolveTCPAddr("tcp4", g.host)
	if err != nil || !a.IP.IsLoopback() || a.Port <= port || a.Port > port+20 ||
		!strings.HasPrefix(g.Base, "http://"+g.host+"/") ||
		len(g.key) < 40 {
		t.Fatal(err, a)
	}
}
