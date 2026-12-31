package withrottle

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/dcc-bigfred/proto/go/pkgs/drive"
)

func isPower(line string) bool { return strings.HasPrefix(line, "PPA") }

// wantRadioStop reads one "power off, power on" pair.
func wantRadioStop(t *testing.T, r *bufio.Reader) {
	t.Helper()
	for _, want := range []string{"PPA0", "PPA1"} {
		if got := drainUntilLine(t, r, isPower); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func wantNoPower(t *testing.T, conn net.Conn, r *bufio.Reader) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	defer func() { _ = conn.SetReadDeadline(time.Now().Add(5 * time.Second)) }()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		if isPower(line) {
			t.Fatalf("unexpected %q", strings.TrimSpace(line))
		}
	}
}

func TestRadioStopReachesEveryHandsetOnce(t *testing.T) {
	srv := startWT(t, Config{LayoutID: 1, CommandStationID: 1, TrackPowerOn: true})
	paired, pairedR := dialWT(t, srv)
	handshakeHU(t, paired, pairedR, "paired")
	pairDevice(srv, "paired")
	unpaired, unpairedR := dialWT(t, srv)
	handshakeHU(t, unpaired, unpairedR, "unpaired")

	// The second round is a new stop, not a repeated one: PPA1 closed the first.
	for range 2 {
		srv.OnRadioStop(context.Background())
		wantRadioStop(t, pairedR)
		wantRadioStop(t, unpairedR)
	}
	wantNoPower(t, paired, pairedR)
	wantNoPower(t, unpaired, unpairedR)
}

func TestGreetingAfterRadioStopSaysPowerOn(t *testing.T) {
	srv := startWT(t, Config{LayoutID: 1, CommandStationID: 1, TrackPowerOn: true})
	srv.OnRadioStop(context.Background())

	conn, r := dialWT(t, srv)
	wtWrite(t, conn, "HUlate")
	if got := drainUntilLine(t, r, isPower); got != "PPA1" {
		t.Fatalf("greeting = %q, want PPA1", got)
	}
	wantNoPower(t, conn, r)
}

func TestRadioStopDoesNotWaitForAStuckHandset(t *testing.T) {
	srv := startWT(t, Config{LayoutID: 1, CommandStationID: 1, TrackPowerOn: true})
	stuck, stuckR := dialWT(t, srv)
	handshakeHU(t, stuck, stuckR, "stuck")
	healthy, healthyR := dialWT(t, srv)
	handshakeHU(t, healthy, healthyR, "healthy")

	// More than the socket buffers hold, to a client that no longer reads: this
	// write keeps the connection busy until the write timeout.
	unblocked := make(chan struct{})
	go func() {
		defer close(unblocked)
		_ = srv.protoServer().SendTo(drive.ClientID(ClientKeyForDevice("stuck")), strings.Repeat("x", 64<<20))
	}()
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	srv.OnRadioStop(context.Background())
	if d := time.Since(start); d > time.Second {
		t.Fatalf("OnRadioStop took %s", d)
	}
	wantRadioStop(t, healthyR)
	select {
	case <-unblocked:
		t.Fatal("the stuck handset was not stuck, the test proves nothing")
	default:
	}
	_ = stuck.Close()
	<-unblocked
}

func TestRadioStopBeforeListening(t *testing.T) {
	srv, err := New(Config{LayoutID: 1, CommandStationID: 1})
	if err != nil {
		t.Fatal(err)
	}
	srv.OnRadioStop(context.Background())
}
