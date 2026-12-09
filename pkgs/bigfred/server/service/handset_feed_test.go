package service

import (
	"context"
	"io"
	"testing"

	"github.com/sirupsen/logrus"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/cmd"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/protocol"
)

type fakeHandsets struct {
	handsets []cmd.Handset
	pending  map[uint]*contract.RemotePendingWire
	builds   int
}

func (f *fakeHandsets) ListStationHandsets(context.Context, uint, uint) ([]cmd.Handset, error) {
	f.builds++
	return append([]cmd.Handset(nil), f.handsets...), nil
}

func (f *fakeHandsets) MyHandsets(_ context.Context, _, _, userID uint, station []cmd.Handset) (cmd.MyHandsets, error) {
	mine := cmd.MyHandsets{Handsets: []cmd.Handset{}, Pending: f.pending[userID]}
	for _, h := range station {
		if h.UserID == userID {
			mine.Handsets = append(mine.Handsets, h)
		}
	}
	return mine, nil
}

func (f *fakeHandsets) StationIDs(context.Context, uint) ([]uint, error) { return []uint{5}, nil }

type fakeAudience struct {
	online []uint
	admin  []protocol.RemoteHandsetsChanged
	user   map[uint][]protocol.MyHandsetsChanged
}

func (a *fakeAudience) OnlineUserIDs(uint) []uint { return a.online }
func (a *fakeAudience) LayoutIDsWithOnlineUsers() []uint {
	if len(a.online) == 0 {
		return nil
	}
	return []uint{1}
}
func (a *fakeAudience) BroadcastToLayoutAdmins(_ uint, _ string, payload any) {
	a.admin = append(a.admin, payload.(protocol.RemoteHandsetsChanged))
}
func (a *fakeAudience) BroadcastToUserInLayout(_, userID uint, _ string, payload any) {
	a.user[userID] = append(a.user[userID], payload.(protocol.MyHandsetsChanged))
}

type feedFixture struct {
	t    *testing.T
	src  *fakeHandsets
	hub  *fakeAudience
	feed *HandsetFeed
}

// newFeedFixture has alice (7) with a handset and bob (8) without, both online.
func newFeedFixture(t *testing.T) *feedFixture {
	log := logrus.New()
	log.SetOutput(io.Discard)
	f := &feedFixture{
		t: t,
		src: &fakeHandsets{
			handsets: []cmd.Handset{{ClientKey: "withrottle:a", UserID: 7, Online: true, LastSeenAt: 1000, Ping: &contract.HandsetPingWire{RTTMicros: 4000, At: 1, LastReplyAt: 1}}},
			pending:  map[uint]*contract.RemotePendingWire{},
		},
		hub: &fakeAudience{online: []uint{7, 8}, user: map[uint][]protocol.MyHandsetsChanged{}},
	}
	f.feed = NewHandsetFeed(f.src, f.hub, log)
	f.change()
	f.want("first state", 1, 1, 1)
	return f
}

// change announces a change and lets the feed send it.
func (f *feedFixture) change() {
	f.feed.Notify(1, 5)
	f.feed.flush(context.Background())
}

func (f *feedFixture) want(what string, admin, alice, bob int) {
	f.t.Helper()
	if a, u, b := len(f.hub.admin), len(f.hub.user[7]), len(f.hub.user[8]); a != admin || u != alice || b != bob {
		f.t.Fatalf("%s: sent admin=%d alice=%d bob=%d, want %d %d %d", what, a, u, b, admin, alice, bob)
	}
}

func TestFeedSendsEachUserOnlyTheirHandsets(t *testing.T) {
	f := newFeedFixture(t)
	if got := f.hub.user[8][0].Handsets; len(got) != 0 {
		t.Fatalf("bob received %v", got)
	}
	f.src.handsets[0].Report = &contract.HandsetReport{Battery: &contract.HandsetBattery{Percent: 50}}
	f.change()
	f.want("alice's battery changed", 2, 2, 1)
}

func TestFeedIgnoresMereActivity(t *testing.T) {
	f := newFeedFixture(t)
	h := &f.src.handsets[0]
	h.LastSeenAt, h.ExpiresAt = 9000, 9999
	h.Ping = &contract.HandsetPingWire{RTTMicros: 4000, At: 2, LastReplyAt: 2}
	f.change()
	f.want("only times moved", 1, 1, 1)

	h.Online = false
	f.change()
	f.want("went offline", 2, 2, 1)
}

func TestFeedSendsTheEmptyListAfterTheLastUnpair(t *testing.T) {
	f := newFeedFixture(t)
	f.src.handsets = nil
	f.change()
	f.want("unpaired", 2, 2, 1)
	if got := f.hub.user[7][1].Handsets; got == nil || len(got) != 0 {
		t.Fatalf("alice received %#v, want an empty list", got)
	}
}

func TestFeedSendsPendingCodesToTheirOwner(t *testing.T) {
	f := newFeedFixture(t)
	f.src.pending[7] = &contract.RemotePendingWire{PairingCode: "120945"}
	f.change()
	f.want("alice has a code", 1, 2, 1)
	if p := f.hub.user[7][1].PendingPairing; p == nil || p.PairingCode != "120945" {
		t.Fatalf("pending = %+v", p)
	}
}

func TestFeedJoinsABurst(t *testing.T) {
	f := newFeedFixture(t)
	builds := f.src.builds
	for range 20 {
		f.feed.Notify(1, 5)
	}
	f.feed.flush(context.Background())
	f.feed.flush(context.Background())
	if got := f.src.builds - builds; got != 1 {
		t.Fatalf("built %d times, want once", got)
	}
}

// Nobody announces an expired session; the sweep finds it.
func TestFeedSweepFindsExpiredSessions(t *testing.T) {
	f := newFeedFixture(t)
	f.src.handsets = nil
	f.feed.notifyAll(context.Background())
	f.feed.flush(context.Background())
	f.want("expired", 2, 2, 1)
}

func TestFeedRestsWhileNobodyIsOnline(t *testing.T) {
	f := newFeedFixture(t)
	builds := f.src.builds
	f.hub.online = nil
	f.change()
	if f.src.builds != builds {
		t.Fatal("built a list for nobody")
	}
	f.hub.online = []uint{7, 8}
	f.change()
	f.want("came back", 2, 2, 2)
}
