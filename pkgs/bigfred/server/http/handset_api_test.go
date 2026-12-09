package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotepairing"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/cmd"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/domain"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/helpers"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/protocol"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/repo"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/repo/migrations"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/service"
)

const (
	uuidA = "3f2b8c1e-5d4a-4f6b-9c7d-0a1b2c3d4e5f"
	uuidB = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	pin   = "1234"
)

// handsetHub is the whole server on SQLite and miniredis: two command stations on
// one layout, with their WiThrottle servers on ports 12090 and 12091.
type handsetHub struct {
	t        *testing.T
	ctx      context.Context
	router   http.Handler
	store    *remotepairing.Store
	redis    *miniredis.Miniredis
	auth     *cmd.Auth
	audit    *service.AuditService
	layout   domain.Layout
	stations []domain.CommandStation
	users    map[string]domain.User
}

func newHandsetHub(t *testing.T) *handsetHub {
	t.Helper()
	ctx := context.Background()
	db, sqlDB, err := repo.Open(filepath.Join(t.TempDir(), "hub.db"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	migrations.MigrateUp(ctx, db)

	h := &handsetHub{t: t, ctx: ctx, redis: miniredis.RunT(t), users: map[string]domain.User{}}
	rdb := redis.NewClient(&redis.Options{Addr: h.redis.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	h.store = remotepairing.NewStore(rdb)
	h.audit = service.NewAuditService(service.AuditServiceConfig{Redis: service.NewRedisService(service.RedisServiceConfig{Addr: h.redis.Addr()})})

	users, layouts := repo.NewUsers(db), repo.NewLayouts(db)
	stations, layoutCS := repo.NewCommandStations(db), repo.NewLayoutCommandStations(db)
	signalmen := repo.NewLayoutSignalmen(db)
	hash, err := helpers.HashPIN(pin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for login, role := range map[string]domain.Role{"alice": domain.RoleDriver, "bob": domain.RoleDriver, "root": domain.RoleAdmin} {
		u := domain.User{Login: login, PINHash: hash, Role: role, Active: true, CreatedAt: now, UpdatedAt: now}
		if err := users.Insert(ctx, &u); err != nil {
			t.Fatal(err)
		}
		h.users[login] = u
	}
	h.layout = domain.Layout{Name: "Club", AdminPINHash: hash, CreatedAt: now, UpdatedAt: now}
	if err := layouts.Insert(ctx, &h.layout); err != nil {
		t.Fatal(err)
	}
	for i, port := range []uint{12090, 12091} {
		cs := domain.CommandStation{
			Name: fmt.Sprintf("CS%d", i+1), Kind: domain.CommandStationKindLocoNetTCP, ConnectionURI: "tcp://127.0.0.1:1235",
			SpeedSteps: 128, WithrottleServerEnabled: true, WithrottleInboundPort: port, Z21ServerEnabled: i == 0,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := stations.Insert(ctx, &cs); err != nil {
			t.Fatal(err)
		}
		if err := layoutCS.Attach(ctx, &domain.LayoutCommandStation{LayoutID: h.layout.ID, CommandStationID: cs.ID, AddedAt: now}); err != nil {
			t.Fatal(err)
		}
		h.stations = append(h.stations, cs)
	}
	layoutSvc := cmd.NewLayout(db, layouts, repo.NewInterlockings(db), repo.NewLayoutInterlockings(db), stations, layoutCS,
		repo.NewLayoutVehicles(db), repo.NewLayoutTrains(db), signalmen)
	secret := []byte("test-secret-test-secret-test-aaaa")
	h.auth = cmd.NewAuth(users, layoutSvc, signalmen, repo.NewSudoElevations(db), cmd.AuthConfig{JWTSecret: secret})
	remote := cmd.NewRemote(cmd.RemoteConfig{
		Pairing: h.store, Stations: stations, LayoutCS: layoutCS, Layouts: layoutSvc, Auth: h.auth, TokenSecret: secret,
	})
	h.router = NewRouter(RouterConfig{Auth: h.auth, Layouts: layoutSvc, Remote: remote, Audit: h.audit})
	return h
}

// auditLog returns the audit entries, newest first.
func (h *handsetHub) auditLog() []contract.AuditEntryWire {
	h.t.Helper()
	entries, err := h.audit.List(h.ctx, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return entries
}

func (h *handsetHub) do(method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "10.0.0.5:4000"
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *handsetHub) register(uuid string, port int, login, pin string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.do(http.MethodPost, "/handsets-api/v1/remotes/register",
		fmt.Sprintf(`{"uuid":%q,"port":%d,"login":%q,"pin":%q}`, uuid, port, login, pin), nil)
}

func (h *handsetHub) pairWithCode(uuid string, port int, code string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.do(http.MethodPost, "/handsets-api/v1/remotes/pair-with-code",
		fmt.Sprintf(`{"uuid":%q,"port":%d,"pairingCode":%q}`, uuid, port, code), nil)
}

// as calls the browser API with a session of login.
func (h *handsetHub) as(login, method, path, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	token, _, err := h.auth.IssueToken(cmd.Identity{User: h.users[login], Layout: h.layout})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.do(method, path, body, map[string]string{"Authorization": "Bearer " + token})
}

func (h *handsetHub) remotesPath(station int) string {
	return fmt.Sprintf("/api/v1/layouts/%d/command-stations/%d/remotes", h.layout.ID, h.stations[station].ID)
}

// code creates a pairing code the way the web UI does.
func (h *handsetHub) code(login string, station int, protocolName string) protocol.RemotePairingResponse {
	h.t.Helper()
	rec := h.as(login, http.MethodPost, h.remotesPath(station)+"/"+protocolName+"/pairing", `{"allowAllVehicles":true}`)
	wantStatus(h.t, rec, http.StatusCreated)
	return decodeAs[protocol.RemotePairingResponse](h.t, rec)
}

func (h *handsetHub) status(login string, station int) protocol.RemoteStatus {
	h.t.Helper()
	rec := h.as(login, http.MethodGet, h.remotesPath(station)+"/status", "")
	wantStatus(h.t, rec, http.StatusOK)
	return decodeAs[protocol.RemoteStatus](h.t, rec)
}

func (h *handsetHub) uuidsOf(login string, station int) []string {
	h.t.Helper()
	out := []string{}
	for _, hs := range h.status(login, station).Handsets {
		out = append(out, hs.UUID)
	}
	slices.Sort(out)
	return out
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, want, rec.Body.String())
	}
}

func wantError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	wantStatus(t, rec, status)
	if got := decodeAs[map[string]string](t, rec)["error"]; got != code {
		t.Fatalf("error = %q, want %q", got, code)
	}
}

func decodeAs[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return v
}

// Both ways of pairing answer the same way.
func TestHandsetPairing(t *testing.T) {
	for _, tc := range []struct {
		name string
		pair func(h *handsetHub) func() *httptest.ResponseRecorder
	}{
		{"register with login and PIN", func(h *handsetHub) func() *httptest.ResponseRecorder {
			return func() *httptest.ResponseRecorder { return h.register(uuidA, 12090, "alice", pin) }
		}},
		{"pair with a code from the web UI", func(h *handsetHub) func() *httptest.ResponseRecorder {
			code := h.code("alice", 0, "withrottle").PairingCode
			return func() *httptest.ResponseRecorder { return h.pairWithCode(uuidA, 12090, code) }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandsetHub(t)
			pair := tc.pair(h)

			first := pair()
			wantStatus(t, first, http.StatusCreated)
			before := h.status("alice", 0)
			if before.PendingPairing != nil {
				t.Fatal("the code is still pending")
			}
			if got := h.uuidsOf("alice", 0); !slices.Equal(got, []string{uuidA}) {
				t.Fatalf("alice's handsets = %v", got)
			}

			again := pair()
			wantStatus(t, again, http.StatusOK)
			if a, b := first.Body.String(), again.Body.String(); a != b {
				t.Fatalf("token changed: %s, %s", a, b)
			}
			if after := h.status("alice", 0); after.Handsets[0].PairedAt != before.Handsets[0].PairedAt {
				t.Fatal("repeating the call made a new session")
			}
			if n := len(h.auditLog()); n != 1 {
				t.Fatalf("%d audit entries, want 1 for the pairing and none for the repeat", n)
			}
		})
	}
}

func TestTwoHandsetsOfOneUserDoNotCompete(t *testing.T) {
	h := newHandsetHub(t)
	code := h.code("alice", 0, "withrottle").PairingCode
	wantStatus(t, h.register(uuidA, 12090, "alice", pin), http.StatusCreated)
	if h.status("alice", 0).PendingPairing == nil {
		t.Fatal("a handset that registers itself consumed the code from the web UI")
	}
	wantStatus(t, h.pairWithCode(uuidB, 12090, code), http.StatusCreated)
	if got := h.uuidsOf("alice", 0); !slices.Equal(got, []string{uuidA, uuidB}) {
		t.Fatalf("alice's handsets = %v", got)
	}
	for _, hs := range h.status("alice", 0).Handsets {
		if want := hs.UUID == uuidB; hs.ByCode != want {
			t.Fatalf("%s: byCode=%v, want %v", hs.UUID, hs.ByCode, want)
		}
	}
}

func TestHandsetPairingPicksTheStationOfThePort(t *testing.T) {
	h := newHandsetHub(t)
	wantStatus(t, h.register(uuidA, 12091, "alice", pin), http.StatusCreated)
	if got := h.uuidsOf("alice", 0); len(got) != 0 {
		t.Fatalf("station 1 has %v", got)
	}
	if got := h.uuidsOf("alice", 1); !slices.Equal(got, []string{uuidA}) {
		t.Fatalf("station 2 has %v", got)
	}
	wantError(t, h.register(uuidA, 9999, "alice", pin), http.StatusNotFound, "station_not_found")

	code := h.code("alice", 0, "withrottle").PairingCode
	wantError(t, h.pairWithCode(uuidB, 12091, code), http.StatusUnauthorized, "invalid_pairing_code")
	wantStatus(t, h.pairWithCode(uuidB, 12090, code), http.StatusCreated)
}

func TestHandsetPairingErrors(t *testing.T) {
	h := newHandsetHub(t)
	wantError(t, h.register(uuidA, 12090, "alice", "9999"), http.StatusUnauthorized, "invalid_credentials")
	wantError(t, h.register(uuidA, 12090, "alice", "12x"), http.StatusUnauthorized, "invalid_credentials")
	wantError(t, h.register(uuidA, 12090, "nobody", pin), http.StatusUnauthorized, "invalid_credentials")
	wantError(t, h.register("4242", 12090, "alice", pin), http.StatusBadRequest, "invalid_request")
	wantError(t, h.register(uuidA, 0, "alice", pin), http.StatusBadRequest, "invalid_request")
	wantError(t, h.pairWithCode(uuidA, 12090, "000000"), http.StatusUnauthorized, "invalid_pairing_code")
	wantError(t, h.pairWithCode(uuidA, 12090, ""), http.StatusUnauthorized, "invalid_pairing_code")

	code := h.code("alice", 0, "withrottle").PairingCode
	h.redis.FastForward(contract.RemotePairingReqTTL + time.Second)
	wantError(t, h.pairWithCode(uuidA, 12090, code), http.StatusUnauthorized, "invalid_pairing_code")

	for _, e := range h.auditLog() {
		for k, v := range e.Vars {
			if v == "9999" || v == "12x" || v == code {
				t.Fatalf("audit entry holds a secret in %s", k)
			}
		}
	}
}

func TestPairWithCodeLeavesZ21CodesAlone(t *testing.T) {
	h := newHandsetHub(t)
	z21 := h.code("alice", 0, "z21")
	digits := fmt.Sprintf("%03d%03d", z21.PairingCV3, z21.PairingCV4)
	wantError(t, h.pairWithCode(uuidA, 12090, digits), http.StatusUnauthorized, "invalid_pairing_code")
	wantStatus(t, h.register(uuidA, 12090, "alice", pin), http.StatusCreated)
	if _, ok, err := h.store.PairViaCV3CV4(h.ctx, h.layout.ID, h.stations[0].ID, z21.PairingCV3, z21.PairingCV4, "z21:10.0.0.8:40001", contract.NowMS()); err != nil || !ok {
		t.Fatalf("z21 code no longer works: ok=%v err=%v", ok, err)
	}
	if n := len(h.status("alice", 0).Handsets); n != 2 {
		t.Fatalf("alice has %d handsets, want the LongFred and the Z21 one", n)
	}
}

func TestRegisterByAnotherUserTakesTheHandset(t *testing.T) {
	h := newHandsetHub(t)
	wantStatus(t, h.register(uuidA, 12090, "alice", pin), http.StatusCreated)
	wantStatus(t, h.register(uuidA, 12090, "bob", pin), http.StatusCreated)
	if got := h.uuidsOf("alice", 0); len(got) != 0 {
		t.Fatalf("alice still has %v", got)
	}
	if got := h.uuidsOf("bob", 0); !slices.Equal(got, []string{uuidA}) {
		t.Fatalf("bob has %v", got)
	}
}

func TestHandsetFailureLimit(t *testing.T) {
	h := newHandsetHub(t)
	// A caller cannot get a fresh allowance by changing a header.
	guess := func(i int) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, "/handsets-api/v1/remotes/pair-with-code",
			fmt.Sprintf(`{"uuid":"3f2b8c1e-5d4a-4f6b-9c7d-%012d","port":12090,"pairingCode":"%06d"}`, i+1, i),
			map[string]string{"X-Forwarded-For": fmt.Sprintf("10.9.0.%d", i), "X-Real-IP": fmt.Sprintf("10.9.1.%d", i)})
	}
	for i := range handsetFailuresPerKey {
		wantStatus(t, guess(i), http.StatusUnauthorized)
	}
	wantError(t, guess(handsetFailuresPerKey), http.StatusTooManyRequests, "rate_limited")
}

func TestCodeFailuresAreLimitedForAllCallersTogether(t *testing.T) {
	l := newFailureLimiter(handsetCodeFailures)
	now := time.Unix(100, 0)
	for range handsetCodeFailures {
		if l.blocked(now, "all") {
			t.Fatal("blocked too early")
		}
		l.fail(now, "all")
	}
	if !l.blocked(now, "all") {
		t.Fatal("not blocked")
	}
	if l.blocked(now.Add(handsetFailureWindow), "all") {
		t.Fatal("the window does not end")
	}
}

func TestLimiterDoesNotLockOutNewKeysWhenFull(t *testing.T) {
	l := newFailureLimiter(1)
	now := time.Unix(100, 0)
	for i := range maxHandsetRateKeys {
		l.fail(now, fmt.Sprintf("k%d", i))
	}
	l.fail(now, "victim")
	if l.blocked(now, "victim") {
		t.Fatal("a full table must not block new callers")
	}
}

func (h *handsetHub) report(token, body string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.do(http.MethodPost, "/handsets-api/v1/remotes/report", body, map[string]string{"Authorization": "Bearer " + token})
}

func (h *handsetHub) pairedToken(uuid, login string) string {
	h.t.Helper()
	return decodeAs[handsetPairedResponse](h.t, h.register(uuid, 12090, login, pin)).Token
}

func TestHandsetReport(t *testing.T) {
	h := newHandsetHub(t)
	token := h.pairedToken(uuidA, "alice")
	body := fmt.Sprintf(`{"uuid":%q,"port":12090,"hostname":"longred_ab12cd","name":"Yard","firmware":"0.1.0",
		"battery":{"percent":87,"millivolts":4010,"usbPower":true,"charge":"fast"},
		"network":{"ssid":"hall","password":"hunter2","channel":6,"rssi":-61,"dhcp":true,"roaming":{"r":"on","k":"off","v":"unsupported"}}}`, uuidA)
	wantStatus(t, h.report(token, body), http.StatusNoContent)

	got := h.status("alice", 0).Handsets[0]
	if got.Hostname != "longred_ab12cd" || got.Name != "Yard" || got.ReportedAt == 0 {
		t.Fatalf("handset = %+v", got)
	}
	if got.Report.Battery.Percent != 87 || *got.Report.Network.RSSI != -61 || got.Report.Network.Roaming.R != "on" {
		t.Fatalf("report = %+v", got.Report)
	}
	for _, key := range h.redis.Keys() {
		if raw, err := h.redis.Get(key); err == nil && strings.Contains(raw, "hunter2") {
			t.Fatalf("%s holds the Wi-Fi password", key)
		}
	}

	minimal := fmt.Sprintf(`{"uuid":%q,"port":12090}`, uuidA)
	wantStatus(t, h.report(token, minimal), http.StatusNoContent)
	wantError(t, h.report("", minimal), http.StatusUnauthorized, "invalid_token")
	wantError(t, h.report(h.pairedToken(uuidB, "bob"), minimal), http.StatusUnauthorized, "invalid_token")
	wantError(t, h.report(token, fmt.Sprintf(`{"uuid":%q,"port":12090,"battery":{"percent":200}}`, uuidA)), http.StatusBadRequest, "invalid_request")
	wantError(t, h.report(token, fmt.Sprintf(`{"uuid":%q,"port":12090,"name":%q}`, uuidA, strings.Repeat("x", 5000))), http.StatusBadRequest, "invalid_body")

	rec := h.as("alice", http.MethodDelete, h.remotesPath(0)+"/session?clientKey="+url.QueryEscape("withrottle:"+uuidA), "")
	wantStatus(t, rec, http.StatusNoContent)
	wantError(t, h.report(token, minimal), http.StatusNotFound, "remote_session_not_found")
}

func TestUserUnpairsOnlyOwnHandsets(t *testing.T) {
	h := newHandsetHub(t)
	wantStatus(t, h.register(uuidA, 12090, "alice", pin), http.StatusCreated)
	wantStatus(t, h.register(uuidB, 12090, "alice", pin), http.StatusCreated)
	path := h.remotesPath(0) + "/session?clientKey=" + url.QueryEscape("withrottle:"+uuidA)

	wantError(t, h.as("bob", http.MethodDelete, path, ""), http.StatusNotFound, "remote_session_not_found")
	wantError(t, h.as("alice", http.MethodDelete, h.remotesPath(0)+"/session", ""), http.StatusNotFound, "remote_session_not_found")
	wantStatus(t, h.as("alice", http.MethodDelete, path, ""), http.StatusNoContent)
	if got := h.uuidsOf("alice", 0); !slices.Equal(got, []string{uuidB}) {
		t.Fatalf("alice's handsets = %v", got)
	}
}

func TestAdminSeesAndUnpairsEveryHandset(t *testing.T) {
	h := newHandsetHub(t)
	wantStatus(t, h.register(uuidA, 12090, "alice", pin), http.StatusCreated)
	wantStatus(t, h.register(uuidB, 12091, "bob", pin), http.StatusCreated)
	h.present(0, "withrottle:visitor", "10.0.0.77", time.Second)
	h.present(1, "withrottle:"+uuidB, "10.0.0.6", time.Second)
	if err := h.store.SavePing(h.ctx, "10.0.0.6", 4*time.Millisecond, time.Minute); err != nil {
		t.Fatal(err)
	}
	listPath := fmt.Sprintf("/api/v1/layouts/%d/remotes/handsets", h.layout.ID)
	wantError(t, h.as("alice", http.MethodGet, listPath, ""), http.StatusForbidden, "forbidden")

	rec := h.as("root", http.MethodGet, listPath, "")
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(strings.ToLower(rec.Body.String()), "pairingcode") {
		t.Fatal("the list gives pairing codes away")
	}
	byKey := map[string]cmd.Handset{}
	for _, hs := range decodeAs[protocol.RemoteHandsets](t, rec).Handsets {
		byKey[hs.ClientKey] = hs
	}
	if a := byKey["withrottle:"+uuidA]; a.UserLogin != "alice" || a.CommandStationID != h.stations[0].ID || a.Online {
		t.Fatalf("alice's handset = %+v", a)
	}
	if b := byKey["withrottle:"+uuidB]; b.UserLogin != "bob" || !b.Online || b.IP != "10.0.0.6" || b.Ping == nil || b.Ping.RTTMicros != 4000 {
		t.Fatalf("bob's handset = %+v", b)
	}
	if v, ok := byKey["withrottle:visitor"]; !ok || v.Paired || !v.Online {
		t.Fatalf("unpaired visitor = %+v", v)
	}

	unpair := h.remotesPath(1) + "/handsets?clientKey=" + url.QueryEscape("withrottle:"+uuidB)
	wantError(t, h.as("alice", http.MethodDelete, unpair, ""), http.StatusForbidden, "forbidden")
	wantStatus(t, h.as("root", http.MethodDelete, unpair, ""), http.StatusNoContent)
	if got := h.uuidsOf("bob", 1); len(got) != 0 {
		t.Fatalf("bob still has %v", got)
	}
	last := h.auditLog()[0]
	if last.Msg != "audit_handset_unpaired" || last.ActorLogin != "root" || last.Vars["owner"] != "bob" {
		t.Fatalf("audit = %+v", last)
	}
}

// present writes the presence snapshot dcc-bus would.
func (h *handsetHub) present(station int, clientKey, ip string, ago time.Duration) {
	h.t.Helper()
	cs := h.stations[station].ID
	raw, err := contract.MarshalRemoteClientsSnapshot(contract.RemoteClientsSnapshotWire{
		LayoutID: h.layout.ID, CommandStationID: cs,
		Clients: []contract.RemoteClientWire{{
			ClientKey: clientKey, Protocol: "withrottle", IP: ip, LastSeenAt: contract.NowMS() - ago.Milliseconds(),
		}},
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.redis.Set(contract.RemoteClientsSnapshotKey(h.layout.ID, cs), string(raw)); err != nil {
		h.t.Fatal(err)
	}
}

func TestHandsetIsOnlineOnlyWhileHeard(t *testing.T) {
	h := newHandsetHub(t)
	wantStatus(t, h.register(uuidA, 12090, "alice", pin), http.StatusCreated)
	for ago, want := range map[time.Duration]bool{
		time.Second:      true,
		70 * time.Second: true, // a Z21 handset may be silent for 60 s
		2 * time.Minute:  false,
	} {
		h.present(0, "withrottle:"+uuidA, "10.0.0.5", ago)
		if got := h.status("alice", 0).Handsets[0].Online; got != want {
			t.Errorf("heard %s ago: online=%v, want %v", ago, got, want)
		}
	}
}
