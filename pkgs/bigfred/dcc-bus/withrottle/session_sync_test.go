package withrottle

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotepairing"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotes"
)

const syncDevice = "3f2b8c1e-5d4a-4f6b-9c7d-0a1b2c3d4e5f"

// syncFixture is a WiThrottle server with a running coordinator, as in dcc-bus.
type syncFixture struct {
	t        *testing.T
	store    *remotepairing.Store
	srv      *Server
	released chan string
}

func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	f := &syncFixture{t: t, store: testPairingStore(t), released: make(chan string, 8)}
	coordinator := remotes.NewCoordinator(remotes.CoordinatorConfig{
		LayoutID: 1, CommandStationID: 1, Store: f.store,
	})
	coordinator.RegisterOnUnpair(func(key string) { f.released <- key })
	f.srv = startWT(t, Config{
		LayoutID: 1, CommandStationID: 1, Store: f.store, Coordinator: coordinator, HeartbeatSecs: 10,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go coordinator.Run(ctx)
	wait, done := context.WithTimeout(ctx, 3*time.Second)
	defer done()
	if err := coordinator.WaitSyncSubscriber(wait); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *syncFixture) connect() (net.Conn, *bufio.Reader) {
	f.t.Helper()
	conn, r := dialWT(f.t, f.srv)
	handshakeHU(f.t, conn, r, syncDevice)
	return conn, r
}

// register does what loco-server does when a handset registers over HTTP.
func (f *syncFixture) register(userID uint, pairedAt int64) {
	f.t.Helper()
	ctx := context.Background()
	key := ClientKeyForDevice(syncDevice)
	if err := f.store.CreateSession(ctx, 1, 1, contract.RemoteSessionWire{
		Protocol: contract.RemoteProtocolWithrottle, UserID: userID, AllowAllVehicles: true,
		PairedAt: pairedAt, LastSeenAt: pairedAt, ClientKey: key,
	}); err != nil {
		f.t.Fatal(err)
	}
	f.publish(contract.RemoteSessionSyncPair)
}

func (f *syncFixture) publish(action string) {
	f.t.Helper()
	if err := f.store.PublishSessionSync(context.Background(), 1, 1, ClientKeyForDevice(syncDevice), action); err != nil {
		f.t.Fatal(err)
	}
}

func isPaired(line string) bool { return strings.HasPrefix(line, "HmPaired as ") }

func wantQuiet(t *testing.T, conn net.Conn, r *bufio.Reader, why string) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	defer func() { _ = conn.SetReadDeadline(time.Now().Add(5 * time.Second)) }()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		if isPaired(line) {
			t.Fatalf("unexpected %q: %s", strings.TrimSpace(line), why)
		}
	}
}

func TestRegistrationReachesTheConnectedHandset(t *testing.T) {
	f := newSyncFixture(t)
	conn, r := f.connect()
	wtWrite(t, conn, "NYard")

	f.register(9, 1000)
	if line := drainUntilLine(t, r, isPaired); line != "HmPaired as 9" {
		t.Fatalf("got %q", line)
	}
	// The handset may repeat the call; the answer is the same session.
	f.publish(contract.RemoteSessionSyncPair)
	wantQuiet(t, conn, r, "nothing changed")

	active, ok, err := f.store.GetActiveByClientKey(context.Background(), 1, 1, ClientKeyForDevice(syncDevice))
	if err != nil || !ok {
		t.Fatalf("session: ok=%v err=%v", ok, err)
	}
	if active.Name != "Yard" || active.IP != "127.0.0.1" {
		t.Fatalf("name=%q ip=%q, want what the handset connected with", active.Name, active.IP)
	}
}

func TestReconnectOfAPairedHandsetIsSilent(t *testing.T) {
	f := newSyncFixture(t)
	f.register(9, 1000)
	conn, r := f.connect()
	if !f.srv.registry.IsPaired(ClientKeyForDevice(syncDevice)) {
		t.Fatal("session not loaded on connect")
	}
	wantQuiet(t, conn, r, "it was paired before it connected")
}

func TestPairingByAnotherUserFreesTheLocos(t *testing.T) {
	f := newSyncFixture(t)
	_, r := f.connect()
	f.register(9, 1000)
	drainUntilLine(t, r, isPaired)

	f.register(10, 2000)
	if line := drainUntilLine(t, r, isPaired); line != "HmPaired as 10" {
		t.Fatalf("got %q", line)
	}
	select {
	case key := <-f.released:
		if key != ClientKeyForDevice(syncDevice) {
			t.Fatalf("released %q", key)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the locos of the previous user were not released")
	}
}

func TestUnpairedHandsetGetsThePairingRoster(t *testing.T) {
	f := newSyncFixture(t)
	_, r := f.connect()
	f.register(9, 1000)
	drainUntilLine(t, r, isPaired)
	key := ClientKeyForDevice(syncDevice)
	f.srv.registry.setLastSpeed(key, '0', 3, 40)

	if err := f.store.Unpair(context.Background(), 1, 1, ClientKeyForDevice(syncDevice)); err != nil {
		t.Fatal(err)
	}
	f.publish(contract.RemoteSessionSyncUnpair)
	drainUntilLine(t, r, func(line string) bool {
		return strings.HasPrefix(line, "RL") && strings.Contains(line, "Pair with BigFred")
	})

	f.register(9, 2000)
	drainUntilLine(t, r, isPaired)
	if speed, ok := f.srv.registry.lastSpeed(key, '0', 3); ok {
		t.Fatalf("speed %d survived the new pairing", speed)
	}
}
