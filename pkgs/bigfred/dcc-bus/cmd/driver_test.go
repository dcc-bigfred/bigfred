package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotes"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/domain"
)

const driverTestUser uint = 7

// driverFixture is one user driving from two handsets and a browser tab.
type driverFixture struct {
	t       *testing.T
	r       *Router
	station *speedRecordingStation
	hub     *stubHub
}

func newDriverFixture(t *testing.T, cfg Config, addrs ...uint16) *driverFixture {
	t.Helper()
	rs, cleanup := testRedis(t)
	t.Cleanup(cleanup)
	vehicles := make([]contract.AllowedVehicle, 0, len(addrs))
	for _, addr := range addrs {
		vehicles = append(vehicles, contract.AllowedVehicle{
			Addr: addr, ControllerUserIDs: []uint{driverTestUser},
			DeadManSwitchOption: string(domain.DeadManSwitchStopHorn), Rp1Function: 3,
		})
	}
	f := &driverFixture{t: t, station: &speedRecordingStation{}, hub: &stubHub{}}
	cfg.Station = f.station
	cfg.Hub = f.hub
	cfg.Redis = rs
	cfg.LayoutID = 1
	cfg.CommandStationID = 1
	cfg.SpeedSteps = 128
	cfg.AllowedVehicles = contract.AllowedVehicles{LayoutID: 1, Vehicles: vehicles}
	r, err := NewRouter(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	return f
}

func handsetActor(clientKey string) Actor {
	return Actor{UserID: driverTestUser, SessionID: remotes.HandsetSessionID(clientKey), Source: "withrottle"}
}

func (f *driverFixture) drive(actor Actor, addr uint16, speed uint8) {
	f.t.Helper()
	res := f.r.HandleSetSpeed(context.Background(), actor, &recordingResponder{}, contract.LocoSetSpeedWire{
		Address: addr, Speed: speed, Forward: true,
	}, "")
	if !res.OK {
		f.t.Fatalf("drive %d: %s", addr, res.Code)
	}
}

// silence runs the idle brake of a handset paired for all vehicles.
func (f *driverFixture) silence(clientKey string, subscribed ...uint16) {
	f.r.ApplyHandsetIdleBrake(context.Background(),
		remotes.HandsetSession{ClientKey: clientKey, UserID: driverTestUser},
		subscribed, remotes.DriveScope{AllowAllVehicles: true})
}

func (f *driverFixture) wantMoving(addr uint16, why string) {
	f.t.Helper()
	if f.r.store.Snapshot(addr).Speed == 0 {
		f.t.Fatalf("loco %d stopped: %s", addr, why)
	}
}

func (f *driverFixture) wantStopped(addr uint16, why string) {
	f.t.Helper()
	if got := f.r.store.Snapshot(addr).Speed; got != 0 {
		f.t.Fatalf("loco %d still runs at %d: %s", addr, got, why)
	}
}

func TestSilentHandsetStopsOnlyWhatItDrives(t *testing.T) {
	a, b := handsetActor("withrottle:a"), handsetActor("withrottle:b")

	t.Run("own loco stops, the other handset's runs on", func(t *testing.T) {
		f := newDriverFixture(t, Config{}, 10, 20)
		f.drive(a, 10, 40)
		f.drive(b, 20, 40)
		f.silence("withrottle:a", 10)
		f.wantStopped(10, "its driver went silent")
		f.wantMoving(20, "handset b drives it")
	})

	t.Run("watching a loco does not make the watcher its driver", func(t *testing.T) {
		f := newDriverFixture(t, Config{}, 20)
		f.drive(b, 20, 40)
		f.silence("withrottle:a", 20)
		f.wantMoving(20, "handset b drives it")
	})

	t.Run("a function press does not take the loco over", func(t *testing.T) {
		f := newDriverFixture(t, Config{}, 10)
		f.drive(a, 10, 40)
		res := f.r.HandleSetFunction(context.Background(), b, &recordingResponder{}, contract.LocoSetFunctionWire{
			Address: 10, Function: 2, On: true,
		}, "")
		if !res.OK {
			t.Fatalf("function: %s", res.Code)
		}
		f.silence("withrottle:a", 10)
		f.wantStopped(10, "handset a still was the driver")
	})

	t.Run("an unknown driver stops the loco", func(t *testing.T) {
		f := newDriverFixture(t, Config{}, 10)
		seedMovingVehicle(f.r, 10, driverTestUser, 40)
		f.silence("withrottle:a", 10)
		f.wantStopped(10, "nobody is known to drive it")
	})
}

// The driver goes away while another session still holds the loco: without a
// stop it would run on with nobody at the throttle.
func TestLocoStopsWhenItsDriverLeaves(t *testing.T) {
	ctx := context.Background()
	a, b := handsetActor("withrottle:a"), handsetActor("withrottle:b")
	tab := Actor{UserID: driverTestUser, SessionID: "tab-1"}

	cases := []struct {
		name   string
		driver Actor
		leave  func(f *driverFixture)
	}{
		{"handset disconnects", b, func(f *driverFixture) {
			f.r.ReleaseHandsetSession(b.SessionID)
		}},
		{"handset selects another loco", b, func(f *driverFixture) {
			f.r.Release(remotes.ThrottleActor{UserID: b.UserID, SessionID: b.SessionID, Source: b.Source}, 10)
		}},
		{"browser tab closes, another stays open", tab, func(f *driverFixture) {
			f.hub.sessions = []SessionView{{ID: "tab-2", UserID: driverTestUser}}
			f.r.HandleSessionClose(ctx, tab, "ws_closed")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newDriverFixture(t, Config{}, 10)
			f.drive(a, 10, 20)
			f.drive(tc.driver, 10, 40)
			tc.leave(f)
			f.wantStopped(10, "its driver left")
		})
	}

	t.Run("a holder who is not the driver leaves", func(t *testing.T) {
		f := newDriverFixture(t, Config{}, 10)
		f.drive(a, 10, 20)
		f.drive(b, 10, 40)
		f.r.ReleaseHandsetSession(a.SessionID)
		f.wantMoving(10, "handset b drives it")
	})
}

// LAN_LOGOFF and Q are a normal sign-off: the train stops, the horn stays quiet.
func TestSignOffStopsWithoutTheDeadManHorn(t *testing.T) {
	a, b := handsetActor("z21:10.0.0.8:40001"), handsetActor("withrottle:b")
	for _, name := range []string{"last holder", "held by another handset too"} {
		t.Run(name, func(t *testing.T) {
			f := newDriverFixture(t, Config{}, 10)
			if name != "last holder" {
				f.drive(b, 10, 20)
			}
			f.drive(a, 10, 40)
			f.r.ReleaseHandsetSession(a.SessionID)
			f.wantStopped(10, "its driver signed off")
			time.Sleep(50 * time.Millisecond) // the horn would sound from a goroutine
			if fns := f.station.functions(); len(fns) != 0 {
				t.Fatalf("functions sent on sign-off: %v", fns)
			}
		})
	}

	t.Run("a silent handset does sound it", func(t *testing.T) {
		f := newDriverFixture(t, Config{}, 10)
		f.drive(a, 10, 40)
		f.silence("z21:10.0.0.8:40001", 10)
		deadline := time.Now().Add(2 * time.Second)
		for len(f.station.functions()) == 0 {
			if time.Now().After(deadline) {
				t.Fatal("no dead-man horn")
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
}

func TestLastTabCloseKeepsHandsetTrainsRunning(t *testing.T) {
	a := handsetActor("withrottle:a")
	tab := Actor{UserID: driverTestUser, SessionID: "tab-1"}
	f := newDriverFixture(t, Config{}, 10, 20)
	f.drive(a, 10, 40)
	f.drive(tab, 20, 40)

	tab.ClosingSubscribedAddrs = []uint16{10, 20}
	f.r.HandleSessionClose(context.Background(), tab, "ws_closed")

	f.wantMoving(10, "a live handset drives it")
	f.wantStopped(20, "it was driven from the closed tab")
}

func TestRadioStopStopsHandsetTrainsToo(t *testing.T) {
	f := newDriverFixture(t, Config{}, 10, 20)
	f.drive(handsetActor("withrottle:a"), 10, 40)
	f.drive(Actor{UserID: driverTestUser, SessionID: "tab-1"}, 20, 40)
	f.hub.sessions = []SessionView{{ID: "tab-1", UserID: driverTestUser, SubscribedAddrs: []uint16{10, 20}}}

	f.r.HandleRadioStop(context.Background())

	f.wantStopped(10, "radio stop")
	f.wantStopped(20, "radio stop")
}

// Single-vehicle control brakes the user's other loco without becoming its
// driver or taking a lease on it.
func TestSingleVehicleBrakeDoesNotTakeOver(t *testing.T) {
	a, b := handsetActor("withrottle:a"), handsetActor("withrottle:b")
	f := newDriverFixture(t, Config{SingleVehicleControl: true}, 10, 20)
	f.drive(b, 20, 40)
	f.drive(a, 10, 40)
	f.wantStopped(20, "single-vehicle control")
	if f.r.leaser.Holds(a.SessionID, 20) {
		t.Fatal("handset a holds a lease on the loco it only braked")
	}
}
