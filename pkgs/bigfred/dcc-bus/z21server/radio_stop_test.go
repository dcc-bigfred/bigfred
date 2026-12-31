package z21server

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
)

type radioStopDrive struct {
	stubInboundDrive
	triggered chan string
}

func (d *radioStopDrive) TriggerLayoutRadioStop(_ context.Context, _ uint, source string) error {
	d.triggered <- source
	return nil
}

// connectZ21 registers a client with the given broadcast flags on srv.
func connectZ21(t *testing.T, srv *Server, flags uint32) (*net.UDPConn, string) {
	t.Helper()
	conn := dialZ21(t, srv)
	if _, err := conn.Write([]byte{0x04, 0x00, 0x10, 0x00}); err != nil {
		t.Fatal(err)
	}
	readZ21(t, conn)
	key := clientKey(conn.LocalAddr().(*net.UDPAddr))
	srv.registry.SetBroadcastFlags(key, flags)
	return conn, key
}

func readZ21(t *testing.T, conn *net.UDPConn) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf[:n]
}

func wantSilentZ21(t *testing.T, conn *net.UDPConn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	buf := make([]byte, 64)
	if n, err := conn.Read(buf); err == nil {
		t.Fatalf("unexpected packet % X", buf[:n])
	}
}

func TestRadioStopReachesEveryListeningClientOnce(t *testing.T) {
	srv := startZ21(t, Config{})
	a, _ := connectZ21(t, srv, broadcastFlagDriving)
	b, _ := connectZ21(t, srv, broadcastFlagDriving|broadcastFlagSystemState)
	deaf, _ := connectZ21(t, srv, 0)

	srv.OnRadioStop(context.Background())
	for _, conn := range []*net.UDPConn{a, b} {
		if got, want := readZ21(t, conn), buildBCStoppedReply(); !bytes.Equal(got, want) {
			t.Fatalf("got % X, want BC_STOPPED % X", got, want)
		}
		if got, want := readZ21(t, conn), buildBCTrackPowerReply(true); !bytes.Equal(got, want) {
			t.Fatalf("got % X, want BC_TRACK_POWER_ON % X", got, want)
		}
		wantSilentZ21(t, conn)
	}
	wantSilentZ21(t, deaf)
}

// The radio stop comes back over the layout channel and is announced then. The
// handler must not announce it as well.
func TestTrackPowerOffTriggersRadioStopWithoutBroadcast(t *testing.T) {
	drive := &radioStopDrive{triggered: make(chan string, 1)}
	srv := startZ21(t, Config{Drive: drive})
	sender, key := connectZ21(t, srv, broadcastFlagDriving)
	other, _ := connectZ21(t, srv, broadcastFlagDriving)
	srv.registry.SetPaired(key, &contract.Z21PairingActiveWire{ClientKey: key, UserID: 7})

	if _, err := sender.Write([]byte{0x07, 0x00, 0x40, 0x00, 0x21, 0x80, 0xA1}); err != nil {
		t.Fatal(err)
	}
	select {
	case source := <-drive.triggered:
		if source != contract.RemoteProtocolZ21 {
			t.Fatalf("source = %q", source)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no radio stop")
	}
	wantSilentZ21(t, sender)
	wantSilentZ21(t, other)
}
