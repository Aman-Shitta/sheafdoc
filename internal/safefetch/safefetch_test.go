package safefetch

import (
	"net/netip"
	"testing"
)

func TestPublic(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "::1", "fd00::1", "::ffff:127.0.0.1", "0.0.0.0"} {
		if Public(netip.MustParseAddr(s)) {
			t.Error("allowed", s)
		}
	}
	if !Public(netip.MustParseAddr("93.184.216.34")) {
		t.Error("blocked public address")
	}
}
