package remotes

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotepairing"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotes/inbound"
)

// After a restart of dcc-bus a Z21 handset that speaks keeps its session, one
// that does not is dropped, and protocols with lasting sessions are left alone.
func TestUnpairOrphans(t *testing.T) {
	const (
		spoke    = "z21:10.0.0.8:40001"
		silent   = "z21:10.0.0.8:39000"
		throttle = "withrottle:a"
	)
	withrottlePolicy := ProtocolPolicy{SweepKeepsPairing: true}
	for _, tc := range []struct {
		name     string
		policies map[string]ProtocolPolicy
		gone     []string
		kept     []string
	}{
		{"z21 by ip and port", map[string]ProtocolPolicy{"z21": {}, "withrottle": withrottlePolicy}, []string{silent}, []string{spoke, throttle}},
		{"z21 with ip stickiness", map[string]ProtocolPolicy{"z21": {IPStickiness: true}}, nil, []string{spoke, silent, throttle}},
		{"z21 switched off", map[string]ProtocolPolicy{"withrottle": withrottlePolicy}, nil, []string{spoke, silent, throttle}},
		{"withrottle switched off", map[string]ProtocolPolicy{"z21": {}}, []string{silent}, []string{spoke, throttle}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			store := remotepairing.NewStore(rdb)
			ctx := context.Background()
			for _, key := range []string{spoke, silent, throttle} {
				protocol, _ := inbound.ParseClientKey(key)
				if err := store.CreateSession(ctx, 1, 2, contract.RemoteSessionWire{Protocol: protocol, UserID: 9, ClientKey: key}); err != nil {
					t.Fatal(err)
				}
			}
			reg := inbound.NewClientRegistry()
			addr, err := net.ResolveUDPAddr("udp", "10.0.0.8:40001")
			if err != nil {
				t.Fatal(err)
			}
			reg.Touch(contract.RemoteProtocolZ21, addr, time.Now().UTC(), false)
			c := NewCoordinator(CoordinatorConfig{LayoutID: 1, CommandStationID: 2, Registry: reg, Store: store})
			for protocol, policy := range tc.policies {
				c.RegisterPolicy(protocol, policy)
			}

			c.unpairOrphans(ctx)

			check := func(keys []string, want bool) {
				for _, key := range keys {
					if _, ok, err := store.GetActiveByClientKey(ctx, 1, 2, key); err != nil || ok != want {
						t.Errorf("%s: session present=%v (err=%v), want %v", key, ok, err, want)
					}
				}
			}
			check(tc.gone, false)
			check(tc.kept, true)
		})
	}
}
