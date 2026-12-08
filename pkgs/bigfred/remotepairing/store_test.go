package remotepairing_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotepairing"
)

func newTestStore(t *testing.T) (*remotepairing.Store, *miniredis.Miniredis) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	return remotepairing.NewStore(client), mr
}

func TestCreateAndPairViaCV3CV4(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()

	req, err := store.CreateZ21PairingRequest(ctx, remotepairing.CreateZ21PairingInput{
		LayoutID:         1,
		CommandStationID: 2,
		UserID:           9,
		UserLogin:        "alice",
		VehicleIDs:       []string{"V-1"},
		AllowedAddrs:     []uint16{3},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if req.UserLogin != "alice" {
		t.Fatalf("pending UserLogin=%q", req.UserLogin)
	}
	if !contract.ValidPairingCV(req.PairingCV3) || !contract.ValidPairingCV(req.PairingCV4) {
		t.Fatalf("invalid pair: %+v", req)
	}

	pending, ok, err := store.GetPendingByUser(ctx, 1, 2, 9)
	if err != nil || !ok {
		t.Fatalf("pending: ok=%v err=%v", ok, err)
	}
	if pending.PairingCV3 != req.PairingCV3 {
		t.Fatalf("pending mismatch: %+v", pending)
	}

	now := contract.NowMS()
	clientKey := contract.RemoteProtocolZ21 + ":10.0.0.1:21105"
	active, ok, err := store.PairViaCV3CV4(ctx, 1, 2, req.PairingCV3, req.PairingCV4, clientKey, now)
	if err != nil || !ok {
		t.Fatalf("pair: ok=%v err=%v", ok, err)
	}
	if active.ClientKey != clientKey || active.UserID != 9 {
		t.Fatalf("active: %+v", active)
	}
	if active.UserLogin != "alice" {
		t.Fatalf("active UserLogin=%q want alice", active.UserLogin)
	}

	_, ok, err = store.GetPendingByUser(ctx, 1, 2, 9)
	if err != nil || ok {
		t.Fatalf("pending should be gone: ok=%v err=%v", ok, err)
	}

	loaded, ok, err := store.GetActiveByClientKey(ctx, 1, 2, clientKey)
	if err != nil || !ok || loaded.LastSeenAt != now {
		t.Fatalf("load active: ok=%v err=%v active=%+v", ok, err, loaded)
	}
}

func TestPairRejectsInvalidCV(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	_, ok, err := store.PairViaCV3CV4(ctx, 1, 2, 99, 145, "z21:1.2.3.4:1", contract.NowMS())
	if err == nil || ok {
		t.Fatalf("expected invalid CV error, ok=%v err=%v", ok, err)
	}
}

func TestTouchSeenAndUnpair(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()

	req, err := store.CreateZ21PairingRequest(ctx, remotepairing.CreateZ21PairingInput{
		LayoutID:         1,
		CommandStationID: 2,
		UserID:           4,
		AllowAllVehicles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	clientKey := "z21:192.168.1.10:40000"
	if _, ok, err := store.PairViaCV3CV4(ctx, 1, 2, req.PairingCV3, req.PairingCV4, clientKey, contract.NowMS()); err != nil || !ok {
		t.Fatalf("pair: ok=%v err=%v", ok, err)
	}

	touch := contract.NowMS() + int64(time.Second/time.Millisecond)
	if err := store.TouchSeen(ctx, 1, 2, clientKey, touch, 0); err != nil {
		t.Fatal(err)
	}
	active, ok, err := store.GetActiveByClientKey(ctx, 1, 2, clientKey)
	if err != nil || !ok || active.LastSeenAt != touch {
		t.Fatalf("touch: %+v ok=%v err=%v", active, ok, err)
	}

	if err := store.Unpair(ctx, 1, 2, clientKey); err != nil {
		t.Fatal(err)
	}
	_, ok, err = store.GetActiveByClientKey(ctx, 1, 2, clientKey)
	if err != nil || ok {
		t.Fatalf("expected unpaired, ok=%v err=%v", ok, err)
	}
}

func TestCreateReplacesPriorPending(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	in := remotepairing.CreateZ21PairingInput{
		LayoutID:         3,
		CommandStationID: 4,
		UserID:           1,
		AllowedAddrs:     []uint16{10},
	}
	first, err := store.CreateZ21PairingRequest(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateZ21PairingRequest(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if first.PairingCV3 == second.PairingCV3 && first.PairingCV4 == second.PairingCV4 {
		t.Fatalf("expected new pair, got same: %+v", second)
	}
	_, ok, err := store.PairViaCV3CV4(ctx, 3, 4, first.PairingCV3, first.PairingCV4, "z21:1.1.1.1:1", contract.NowMS())
	if err != nil || ok {
		t.Fatalf("stale req should not pair: ok=%v err=%v", ok, err)
	}
}

// pairWithrottle pairs clientKey for user the way the web UI and a handset do.
func pairWithrottle(t *testing.T, store *remotepairing.Store, userID uint, clientKey string) contract.RemoteSessionWire {
	t.Helper()
	ctx := context.Background()
	req, err := store.CreateWithrottlePairingRequest(ctx, remotepairing.CreateWithrottlePairingInput{
		LayoutID: 1, CommandStationID: 2, UserID: userID, AllowAllVehicles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	active, ok, err := store.PairViaWithrottleCode(ctx, 1, 2, req.PairingCode, clientKey, contract.NowMS())
	if err != nil || !ok {
		t.Fatalf("pair %s: ok=%v err=%v", clientKey, ok, err)
	}
	return active
}

func clientKeys(sessions []contract.RemoteSessionWire) []string {
	out := make([]string, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, s.ClientKey)
	}
	slices.Sort(out)
	return out
}

func TestUserMayPairManyHandsets(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()
	z21, err := store.CreateZ21PairingRequest(ctx, remotepairing.CreateZ21PairingInput{
		LayoutID: 1, CommandStationID: 2, UserID: 7, AllowAllVehicles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.PairViaCV3CV4(ctx, 1, 2, z21.PairingCV3, z21.PairingCV4, "z21:10.0.0.2:21105", contract.NowMS()); err != nil || !ok {
		t.Fatalf("pair z21: ok=%v err=%v", ok, err)
	}
	pairWithrottle(t, store, 7, "withrottle:a")
	pairWithrottle(t, store, 7, "withrottle:b")
	pairWithrottle(t, store, 8, "withrottle:other")

	list := func() []string {
		t.Helper()
		sessions, err := store.ListActiveByUser(ctx, 1, 2, 7)
		if err != nil {
			t.Fatal(err)
		}
		return clientKeys(sessions)
	}
	if got, want := list(), []string{"withrottle:a", "withrottle:b", "z21:10.0.0.2:21105"}; !slices.Equal(got, want) {
		t.Fatalf("handsets of user 7 = %v, want %v", got, want)
	}

	if err := store.Unpair(ctx, 1, 2, "withrottle:a"); err != nil {
		t.Fatal(err)
	}
	if got, want := list(), []string{"withrottle:b", "z21:10.0.0.2:21105"}; !slices.Equal(got, want) {
		t.Fatalf("after unpairing a = %v, want %v", got, want)
	}

	mr.FastForward(contract.RemoteStickySessionIdle + time.Second)
	if got := list(); len(got) != 0 {
		t.Fatalf("expired sessions still listed: %v", got)
	}
}

// A handset taken over by another user belongs to that user only.
func TestHandsetBelongsToTheLastUserWhoPairedIt(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	pairWithrottle(t, store, 7, "withrottle:a")
	if err := store.CreateSession(ctx, 1, 2, contract.RemoteSessionWire{
		Protocol: contract.RemoteProtocolWithrottle, UserID: 8, ClientKey: "withrottle:a", AllowAllVehicles: true,
	}); err != nil {
		t.Fatal(err)
	}
	old, err := store.ListActiveByUser(ctx, 1, 2, 7)
	if err != nil || len(old) != 0 {
		t.Fatalf("previous owner still has %v (err=%v)", clientKeys(old), err)
	}
	now, err := store.ListActiveByUser(ctx, 1, 2, 8)
	if err != nil || len(now) != 1 {
		t.Fatalf("new owner has %v (err=%v)", clientKeys(now), err)
	}
}

func TestDescribeSessionKeepsTheRest(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()
	paired := pairWithrottle(t, store, 7, "withrottle:a")
	key := contract.RemotePairingActiveKey(1, 2, "withrottle:a")
	mr.SetTTL(key, time.Hour)

	if err := store.DescribeSession(ctx, 1, 2, "withrottle:a", "Yard", "10.0.0.5"); err != nil {
		t.Fatal(err)
	}
	if err := store.DescribeSession(ctx, 1, 2, "withrottle:a", "", "10.0.0.6"); err != nil {
		t.Fatal(err)
	}
	got, ok, err := store.GetActiveByClientKey(ctx, 1, 2, "withrottle:a")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.Name != "Yard" || got.IP != "10.0.0.6" {
		t.Fatalf("name=%q ip=%q", got.Name, got.IP)
	}
	if got.PairedAt != paired.PairedAt || got.UserID != 7 || !got.AllowAllVehicles || got.PairingCode != paired.PairingCode {
		t.Fatalf("describe changed the session: %+v", got)
	}
	if ttl := mr.TTL(key); ttl != time.Hour {
		t.Fatalf("ttl = %s, want it kept", ttl)
	}
	if err := store.DescribeSession(ctx, 1, 2, "withrottle:gone", "x", ""); err != nil {
		t.Fatalf("a missing session is not an error: %v", err)
	}
}

func TestPingRemembersTheLastReply(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	save := func(rtt time.Duration) contract.HandsetPingWire {
		t.Helper()
		if err := store.SavePing(ctx, "10.0.0.5", rtt, time.Minute); err != nil {
			t.Fatal(err)
		}
		pings, err := store.Pings(ctx, []string{"10.0.0.5", "10.0.0.9"})
		if err != nil || len(pings) != 1 {
			t.Fatalf("pings=%v err=%v", pings, err)
		}
		return pings["10.0.0.5"]
	}
	if p := save(0); p.LastReplyAt != 0 {
		t.Fatalf("never answered, but lastReplyAt=%d", p.LastReplyAt)
	}
	if p := save(4 * time.Millisecond); p.RTTMicros != 4000 || p.LastReplyAt == 0 {
		t.Fatalf("answered: %+v", p)
	}
	if p := save(0); p.RTTMicros != 0 || p.LastReplyAt == 0 {
		t.Fatalf("timeout after an answer: %+v", p)
	}
}

// TestDedupKeyHasTTL guards against the unbounded-growth regression: the
// reqdedup SET must expire so abandoned pending codes do not eventually
// exhaust the 2500-pair space and make pairing impossible.
func TestDedupKeyHasTTL(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()
	in := remotepairing.CreateZ21PairingInput{
		LayoutID:         1,
		CommandStationID: 1,
		UserID:           11,
		AllowAllVehicles: true,
	}
	if _, err := store.CreateZ21PairingRequest(ctx, in); err != nil {
		t.Fatal(err)
	}
	dedupKey := contract.RemotePairingReqDedupKey(1, 1, contract.RemoteProtocolZ21)
	ttl := mr.TTL(dedupKey)
	if ttl <= 0 {
		t.Fatalf("dedup SET has no TTL (would accumulate labels forever): ttl=%v", ttl)
	}
}

// TestUpdateSessionScopePreservesTTL ensures a PATCH on a sticky session
// does not strip its idle expiry (the previous RMW SET-with-TTL-0 path).
func TestUpdateSessionScopePreservesTTL(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()
	req, err := store.CreateZ21PairingRequest(ctx, remotepairing.CreateZ21PairingInput{
		LayoutID:         1,
		CommandStationID: 2,
		UserID:           21,
		AllowAllVehicles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	clientKey := "z21:10.0.0.21:21105"
	if _, ok, err := store.PairViaCV3CV4(ctx, 1, 2, req.PairingCV3, req.PairingCV4, clientKey, contract.NowMS()); err != nil || !ok {
		t.Fatalf("pair: ok=%v err=%v", ok, err)
	}
	activeKey := contract.RemotePairingActiveKey(1, 2, clientKey)
	const stickyTTL = 30 * time.Minute
	if err := store.TouchSeen(ctx, 1, 2, clientKey, contract.NowMS(), stickyTTL); err != nil {
		t.Fatal(err)
	}
	if got := mr.TTL(activeKey); got <= 0 {
		t.Fatalf("sticky session should have TTL after touch, got %v", got)
	}
	if _, ok, err := store.UpdateSessionScope(ctx, 1, 2, clientKey, []string{"V-1"}, []uint16{3}, false); err != nil || !ok {
		t.Fatalf("update scope: ok=%v err=%v", ok, err)
	}
	if got := mr.TTL(activeKey); got <= 0 {
		t.Fatalf("TTL stripped by UpdateSessionScope: got %v", got)
	}
}

// TestTouchSeenBatchUpdatesAndPreservesTTL verifies the batched seen
// flusher path: multiple clients' lastSeenAt update in one round-trip
// and sticky TTLs are refreshed.
func TestTouchSeenBatchUpdatesAndPreservesTTL(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	clients := []string{"z21:10.0.0.1:40001", "z21:10.0.0.2:40002"}
	for i, ck := range clients {
		req, err := store.CreateZ21PairingRequest(ctx, remotepairing.CreateZ21PairingInput{
			LayoutID: 1, CommandStationID: 2, UserID: uint(100 + i), AllowAllVehicles: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := store.PairViaCV3CV4(ctx, 1, 2, req.PairingCV3, req.PairingCV4, ck, contract.NowMS()); err != nil || !ok {
			t.Fatalf("pair %s: ok=%v err=%v", ck, ok, err)
		}
	}

	const stickyTTL = 30 * time.Minute
	ts := []int64{contract.NowMS() + 1000, contract.NowMS() + 2000}
	if err := store.TouchSeenBatch(ctx, 1, 2, clients, ts, stickyTTL); err != nil {
		t.Fatal(err)
	}

	for i, ck := range clients {
		active, ok, err := store.GetActiveByClientKey(ctx, 1, 2, ck)
		if err != nil || !ok {
			t.Fatalf("get %s: ok=%v err=%v", ck, ok, err)
		}
		if active.LastSeenAt != ts[i] {
			t.Fatalf("lastSeenAt %s: got %d want %d", ck, active.LastSeenAt, ts[i])
		}
		key := contract.RemotePairingActiveKey(1, 2, ck)
		if got := mr.TTL(key); got <= 0 {
			t.Fatalf("sticky TTL not refreshed for %s: %v", ck, got)
		}
	}
}

func TestGetActiveAcceptsLuaEmptyObjectVehicleIds(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()
	clientKey := "z21:10.0.0.9:21105"
	raw := `{"protocol":"z21","userId":9,"vehicleIds":{},"allowedAddrs":{},"allowAllVehicles":true,"pairedAt":1,"lastSeenAt":2,"clientKey":"z21:10.0.0.9:21105"}`
	mr.Set(contract.RemotePairingActiveKey(1, 2, clientKey), raw)

	active, ok, err := store.GetActiveByClientKey(ctx, 1, 2, clientKey)
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if len(active.VehicleIDs) != 0 || len(active.AllowedAddrs) != 0 {
		t.Fatalf("active=%+v", active)
	}
	if !active.AllowAllVehicles || active.UserID != 9 {
		t.Fatalf("active=%+v", active)
	}

	sessions, err := store.ListActiveByUser(ctx, 1, 2, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ClientKey != clientKey {
		t.Fatalf("sessions=%+v", sessions)
	}
}

func TestTouchSeenAllowAllDoesNotWriteObjectVehicleIds(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()
	req, err := store.CreateZ21PairingRequest(ctx, remotepairing.CreateZ21PairingInput{
		LayoutID:         1,
		CommandStationID: 2,
		UserID:           4,
		AllowAllVehicles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	clientKey := "z21:192.168.1.10:40000"
	if _, ok, err := store.PairViaCV3CV4(ctx, 1, 2, req.PairingCV3, req.PairingCV4, clientKey, contract.NowMS()); err != nil || !ok {
		t.Fatalf("pair: ok=%v err=%v", ok, err)
	}

	touch := contract.NowMS() + 1000
	if err := store.TouchSeen(ctx, 1, 2, clientKey, touch, 0); err != nil {
		t.Fatal(err)
	}
	active, ok, err := store.GetActiveByClientKey(ctx, 1, 2, clientKey)
	if err != nil || !ok || active.LastSeenAt != touch {
		t.Fatalf("touch: %+v ok=%v err=%v", active, ok, err)
	}

	got, err := mr.Get(contract.RemotePairingActiveKey(1, 2, clientKey))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, `"vehicleIds":{}`) || strings.Contains(got, `"allowedAddrs":{}`) {
		t.Fatalf("lua cjson object leaked into session JSON: %s", got)
	}
}

func TestUpdateSessionScopeEmptySlicesDoNotWriteObjectVehicleIds(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()
	req, err := store.CreateZ21PairingRequest(ctx, remotepairing.CreateZ21PairingInput{
		LayoutID:         1,
		CommandStationID: 2,
		UserID:           21,
		VehicleIDs:       []string{"V-1"},
		AllowedAddrs:     []uint16{3},
	})
	if err != nil {
		t.Fatal(err)
	}
	clientKey := "z21:10.0.0.21:21105"
	if _, ok, err := store.PairViaCV3CV4(ctx, 1, 2, req.PairingCV3, req.PairingCV4, clientKey, contract.NowMS()); err != nil || !ok {
		t.Fatalf("pair: ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.UpdateSessionScope(ctx, 1, 2, clientKey, nil, nil, true); err != nil || !ok {
		t.Fatalf("update scope: ok=%v err=%v", ok, err)
	}
	got, err := mr.Get(contract.RemotePairingActiveKey(1, 2, clientKey))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, `"vehicleIds":{}`) || strings.Contains(got, `"allowedAddrs":{}`) {
		t.Fatalf("lua cjson object leaked into session JSON: %s", got)
	}
	active, ok, err := store.GetActiveByClientKey(ctx, 1, 2, clientKey)
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if !active.AllowAllVehicles {
		t.Fatalf("expected allow-all, got %+v", active)
	}
}
