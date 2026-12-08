package cmd_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotepairing"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/cmd"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/domain"
	svcerrors "github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/errors"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/repo"
)

func newPairingStore(t *testing.T) (*remotepairing.Store, *miniredis.Miniredis) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	t.Cleanup(mr.Close)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return remotepairing.NewStore(client), mr
}

func attachCS(t *testing.T, ctx context.Context, bundle repo.UsersBundle, layoutID, csID uint) {
	t.Helper()
	now := time.Now().UTC()
	if err := bundle.LayoutCommandStations.Attach(ctx, &domain.LayoutCommandStation{
		LayoutID:         layoutID,
		CommandStationID: csID,
		AddedAt:          now,
	}); err != nil {
		t.Fatalf("attach cs: %v", err)
	}
}

func freshRemoteEnv(t *testing.T) (context.Context, repo.UsersBundle, *remotepairing.Store, *miniredis.Miniredis) {
	t.Helper()
	bundle, cleanup := freshRepo(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	store, mr := newPairingStore(t)
	return ctx, bundle, store, mr
}

func insertRemoteCS(t *testing.T, ctx context.Context, stations *repo.CommandStations, name string, z21, wt bool) domain.CommandStation {
	t.Helper()
	now := time.Now().UTC()
	cs := domain.CommandStation{
		Name:                    name,
		Kind:                    domain.CommandStationKindLocoNetTCP,
		ConnectionURI:           "tcp://127.0.0.1:1235",
		SpeedSteps:              128,
		Z21ServerEnabled:        z21,
		WithrottleServerEnabled: wt,
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if err := stations.Insert(ctx, &cs); err != nil {
		t.Fatalf("insert command station: %v", err)
	}
	return cs
}

func newRemote(store *remotepairing.Store, bundle repo.UsersBundle) *cmd.Remote {
	return cmd.NewRemote(cmd.RemoteConfig{
		Pairing: store, Stations: bundle.CommandStations, LayoutCS: bundle.LayoutCommandStations,
	})
}

func TestStartPairingNeedsTheProtocolOnTheStation(t *testing.T) {
	ctx, bundle, store, _ := freshRemoteEnv(t)
	const layoutID uint = 1
	cs := insertRemoteCS(t, ctx, bundle.CommandStations, "Main", false, true)
	attachCS(t, ctx, bundle, layoutID, cs.ID)
	remote := newRemote(store, bundle)
	in := cmd.RemoteStartPairingInput{AllowAllVehicles: true}

	for protocol, want := range map[string]error{
		contract.RemoteProtocolWithrottle: nil,
		contract.RemoteProtocolZ21:        svcerrors.ErrZ21ServerDisabled,
		"smoke":                           svcerrors.ErrRemoteProtocolUnknown,
	} {
		if _, err := remote.StartPairing(ctx, layoutID, cs.ID, 7, protocol, in); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", protocol, err, want)
		}
	}
	if _, err := remote.StartPairing(ctx, 99, cs.ID, 7, contract.RemoteProtocolWithrottle, in); !errors.Is(err, svcerrors.ErrZ21CommandStationNotOnLayout) {
		t.Errorf("foreign layout: err = %v", err)
	}
}

func TestChangesAreAnnounced(t *testing.T) {
	ctx, bundle, store, _ := freshRemoteEnv(t)
	const layoutID, userID uint = 1, 3
	cs := insertRemoteCS(t, ctx, bundle.CommandStations, "Main", false, true)
	attachCS(t, ctx, bundle, layoutID, cs.ID)
	remote := newRemote(store, bundle)
	calls := 0
	remote.SetChangeNotifier(func(l, c uint) {
		if l != layoutID || c != cs.ID {
			t.Errorf("notified about layout %d station %d", l, c)
		}
		calls++
	})
	announced := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if calls != 1 {
			t.Fatalf("%s: notified %d times, want once", what, calls)
		}
		calls = 0
	}

	_, err := remote.StartPairing(ctx, layoutID, cs.ID, userID, contract.RemoteProtocolWithrottle, cmd.RemoteStartPairingInput{AllowAllVehicles: true})
	announced("start", err)
	announced("cancel", remote.CancelPairing(ctx, layoutID, cs.ID, userID))
	if _, ok, err := store.GetPendingByUser(ctx, layoutID, cs.ID, userID); err != nil || ok {
		t.Fatalf("pending should be gone: ok=%v err=%v", ok, err)
	}

	const key = "withrottle:HUtest"
	if err := store.CreateSession(ctx, layoutID, cs.ID, contract.RemoteSessionWire{Protocol: contract.RemoteProtocolWithrottle, UserID: userID, ClientKey: key}); err != nil {
		t.Fatal(err)
	}
	all := true
	announced("scope", remote.UpdateSession(ctx, layoutID, cs.ID, userID, cmd.RemoteUpdateSessionInput{ClientKey: key, AllowAllVehicles: &all}))
	announced("unpair", remote.Unpair(ctx, layoutID, cs.ID, userID, key))
}
