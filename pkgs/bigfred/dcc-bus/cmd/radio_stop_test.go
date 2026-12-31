package cmd_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/dcc-bus/cmd"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/dcc-bus/protocol"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/dcc-bus/withrottle"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/dcc-bus/ws"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/dcc-bus/z21server"
	"github.com/dcc-bigfred/proto/go/pkgs/commandstation"
)

// stopObserver records how many locos had been stopped when it was told.
type stopObserver struct {
	stopped *atomic.Int32
	seen    []int32
}

func (o *stopObserver) OnLocoStateChanged(context.Context, contract.LocoStateWire, string) {}
func (o *stopObserver) OnRadioStop(context.Context)                                        { o.seen = append(o.seen, o.stopped.Load()) }

func countingStation(stopped *atomic.Int32) commandstation.Station {
	return &commandstation.StubStation{
		SetSpeedFn: func(_ commandstation.LocoAddr, speed uint8, _ bool, _ uint8) error {
			if speed == 1 {
				stopped.Add(1)
			}
			return nil
		},
	}
}

func twoLocos() contract.AllowedVehicles {
	return contract.AllowedVehicles{LayoutID: 2, Vehicles: []contract.AllowedVehicle{{Addr: 3}, {Addr: 10}}}
}

func TestRadioStopTellsObserversOnceAfterTheLocosStopped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	layoutCmd, err := contract.BuildRadioStopCommandPayload(contract.RadioStopCommandWire{TriggeredByUserID: 7})
	if err != nil {
		t.Fatal(err)
	}
	controlCmd, err := json.Marshal(contract.EnvelopeWire{Type: protocol.TypeSystemRadioStop, Payload: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		run  func(*cmd.Router)
	}{
		{"layout channel", func(r *cmd.Router) { r.HandleLayoutRadioStopMessage(ctx, layoutCmd) }},
		{"control channel", func(r *cmd.Router) { r.HandleControlCommand(ctx, controlCmd) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stopped atomic.Int32
			r := newTestRouter(t, countingStation(&stopped), twoLocos())
			obs := &stopObserver{stopped: &stopped}
			r.RegisterLocoObserver(obs)
			tt.run(r)
			if len(obs.seen) != 1 || obs.seen[0] != 2 {
				t.Fatalf("notifications after n stopped locos = %v, want [2]", obs.seen)
			}
		})
	}
}

// radioStopFixture is the part of dcc-bus a Radio Stop runs through: the layout
// channel, the router and both inbound servers with one handset each.
type radioStopFixture struct {
	t       *testing.T
	router  *cmd.Router
	stopped atomic.Int32
	wt      *bufio.Reader
	wtConn  net.Conn
	z21     *net.UDPConn
	z21Key  string
}

func newRadioStopFixture(t *testing.T) *radioStopFixture {
	t.Helper()
	f := &radioStopFixture{t: t}
	log := logrus.New()
	log.SetOutput(io.Discard)
	rs, cleanup := testRedis(t)
	t.Cleanup(cleanup)
	r, err := cmd.NewRouter(context.Background(), cmd.Config{
		Station: countingStation(&f.stopped), Hub: ws.HubPort(ws.NewHub()), Redis: rs, Log: log,
		LayoutID: 2, CommandStationID: 1, SpeedSteps: 128, AllowedVehicles: twoLocos(),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.router = r

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sub, err := rs.SubscribeLayoutRadioStop(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	go func() {
		for msg := range sub.Channel() {
			r.HandleLayoutRadioStopMessage(ctx, []byte(msg.Payload))
		}
	}()

	wtUp, z21Up := make(chan struct{}), make(chan struct{})
	wtSrv, err := withrottle.New(withrottle.Config{
		LayoutID: 2, CommandStationID: 1, Bind: "127.0.0.1", TrackPowerOn: true, Drive: r, Log: log,
		OnListening: func(context.Context) { close(wtUp) },
	})
	if err != nil {
		t.Fatal(err)
	}
	z21Addr := freeUDPAddr(t)
	z21Srv, err := z21server.New(z21server.Config{
		LayoutID: 2, CommandStationID: 1, Bind: "127.0.0.1", Port: uint16(z21Addr.Port), Drive: r, Log: log,
		OnListening: func(context.Context) { close(z21Up) },
	})
	if err != nil {
		t.Fatal(err)
	}
	r.RegisterLocoObserver(wtSrv)
	r.RegisterLocoObserver(z21Srv)
	go func() { _ = wtSrv.Run(ctx) }()
	go func() { _ = z21Srv.Run(ctx) }()
	for _, up := range []chan struct{}{wtUp, z21Up} {
		select {
		case <-up:
		case <-time.After(3 * time.Second):
			t.Fatal("inbound server not listening")
		}
	}

	f.wtConn, err = net.Dial("tcp", wtSrv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.wtConn.Close() })
	f.wt = bufio.NewReader(f.wtConn)
	if _, err := fmt.Fprintln(f.wtConn, "HUhandset"); err != nil {
		t.Fatal(err)
	}
	if got := f.wtPower(); got != "PPA1" {
		t.Fatalf("greeting = %q, want PPA1", got)
	}

	f.z21, err = net.DialUDP("udp", nil, z21Addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.z21.Close() })
	// LAN_SET_BROADCASTFLAGS 0x00000001, then a request with an answer, so that
	// the flags are known to be set.
	f.z21Send(0x08, 0x00, 0x50, 0x00, 0x01, 0x00, 0x00, 0x00)
	f.z21Send(0x04, 0x00, 0x10, 0x00)
	f.z21Read()
	f.z21Key = "z21:" + f.z21.LocalAddr().String()
	z21Srv.RegistryForTest().SetPaired(f.z21Key, &contract.Z21PairingActiveWire{ClientKey: f.z21Key, UserID: 7})
	return f
}

func freeUDPAddr(t *testing.T) *net.UDPAddr {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr)
}

func (f *radioStopFixture) z21Send(pkt ...byte) {
	f.t.Helper()
	if _, err := f.z21.Write(pkt); err != nil {
		f.t.Fatal(err)
	}
}

func (f *radioStopFixture) z21Read() []byte {
	f.t.Helper()
	_ = f.z21.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	n, err := f.z21.Read(buf)
	if err != nil {
		f.t.Fatal(err)
	}
	return buf[:n]
}

// wtPower returns the next PPA line.
func (f *radioStopFixture) wtPower() string {
	f.t.Helper()
	_ = f.wtConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		line, err := f.wt.ReadString('\n')
		if err != nil {
			f.t.Fatal(err)
		}
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "PPA") {
			return line
		}
	}
}

func (f *radioStopFixture) wantAnnouncedOnce() {
	f.t.Helper()
	for _, want := range []string{"PPA0", "PPA1"} {
		if got := f.wtPower(); got != want {
			f.t.Fatalf("withrottle: got %q, want %q", got, want)
		}
	}
	for _, want := range [][]byte{
		{0x07, 0x00, 0x40, 0x00, 0x81, 0x00, 0x81}, // LAN_X_BC_STOPPED
		{0x07, 0x00, 0x40, 0x00, 0x61, 0x01, 0x60}, // LAN_X_BC_TRACK_POWER_ON
	} {
		if got := f.z21Read(); !bytes.Equal(got, want) {
			f.t.Fatalf("z21: got % X, want % X", got, want)
		}
	}
	quiet := time.Now().Add(150 * time.Millisecond)
	_ = f.wtConn.SetReadDeadline(quiet)
	if line, err := f.wt.ReadString('\n'); err == nil {
		f.t.Fatalf("withrottle: unexpected %q", line)
	}
	_ = f.z21.SetReadDeadline(quiet)
	if n, err := f.z21.Read(make([]byte, 64)); err == nil {
		f.t.Fatalf("z21: unexpected packet of %d bytes", n)
	}
}

func TestRadioStopReachesHandsetsFromEverySource(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		trigger func(*radioStopFixture)
	}{
		// loco-server publishes the same command for the web UI.
		{"layout channel", func(f *radioStopFixture) {
			if err := f.router.TriggerLayoutRadioStop(context.Background(), 7, "web"); err != nil {
				f.t.Fatal(err)
			}
		}},
		{"z21 handset", func(f *radioStopFixture) {
			f.z21Send(0x07, 0x00, 0x40, 0x00, 0x21, 0x80, 0xA1) // LAN_X_SET_TRACK_POWER_OFF
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newRadioStopFixture(t)
			// Twice: a second stop is a new one also when nobody drove in between.
			for i := int32(1); i <= 2; i++ {
				tt.trigger(f)
				f.wantAnnouncedOnce()
				if got := f.stopped.Load(); got != 2*i {
					t.Fatalf("locos stopped = %d, want %d", got, 2*i)
				}
			}
		})
	}
}
