// Package remotepairing is the shared Redis store for inbound handset pairing.
// loco-server creates pending requests and sessions of handsets that register
// over HTTP; dcc-bus completes the other pairings and maintains active sessions.
// A user may have any number of handsets per command station.
package remotepairing

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
)

var (
	ErrDuplicatePair    = errors.New("remotepairing: duplicate pairing code among pending requests")
	ErrInvalidPairingCV = errors.New("remotepairing: invalid pairing CV value")
)

const maxPairGenerationAttempts = 32

// scanCount is the SCAN batch: the hub database is small, so one or two round
// trips cover it.
const scanCount = 1000

// luaDropEmptyArrays omits empty Lua tables before cjson.encode so Redis
// lua-cjson does not rewrite vehicleIds/allowedAddrs from [] to {}.
const luaDropEmptyArrays = `
local function drop_empty(t, key)
  local v = t[key]
  if type(v) == 'table' and next(v) == nil then
    t[key] = nil
  end
end
local function drop_empty_scope(s)
  drop_empty(s, 'vehicleIds')
  drop_empty(s, 'allowedAddrs')
end
`

// dedupTTLSlack extends the dedup SET TTL past the pending req TTL so the
// SET auto-cleans once the last pending req on a command station expires.
const dedupTTLSlack = 30 * time.Second

var completePairingScript = redis.NewScript(`
local reqKey = KEYS[1]
local activeKey = KEYS[2]
local pendingByUserKey = KEYS[3]
local dedupKey = KEYS[4]
local pairLabel = ARGV[1]
local activePayload = ARGV[2]
local sessionTTL = ARGV[3]

if redis.call('GET', reqKey) == false then
  return 0
end
redis.call('SET', activeKey, activePayload, 'PX', sessionTTL)
redis.call('DEL', reqKey)
redis.call('DEL', pendingByUserKey)
if dedupKey ~= '' and pairLabel ~= '' then
  redis.call('SREM', dedupKey, pairLabel)
end
return 1
`)

// describeSessionScript records what dcc-bus learns about a connected handset.
// Empty arguments leave the stored value alone; the TTL is preserved.
var describeSessionScript = redis.NewScript(luaDropEmptyArrays + `
local v = redis.call('GET', KEYS[1])
if v == false then return 0 end
local s = cjson.decode(v)
if ARGV[1] ~= '' then s['name'] = ARGV[1] end
if ARGV[2] ~= '' then s['ip'] = ARGV[2] end
drop_empty_scope(s)
redis.call('SET', KEYS[1], cjson.encode(s), 'KEEPTTL')
return 1
`)

// touchSeenScript atomically updates lastSeenAt on an active session and
// refreshes its TTL. Using cjson inside Lua avoids the client-side
// read-modify-write race between TouchSeen (per-packet) and
// UpdateSessionScope (PATCH). It also preserves an existing TTL so a
// scope update on a sticky session does not strip its expiry.
var touchSeenScript = redis.NewScript(luaDropEmptyArrays + `
local v = redis.call('GET', KEYS[1])
if v == false then return 0 end
local s = cjson.decode(v)
s['lastSeenAt'] = tonumber(ARGV[1])
drop_empty_scope(s)
local ttl = redis.call('PTTL', KEYS[1])
if ARGV[2] ~= '' then
  ttl = tonumber(ARGV[2])
end
if ttl and ttl > 0 then
  redis.call('SET', KEYS[1], cjson.encode(s), 'PX', ttl)
else
  redis.call('SET', KEYS[1], cjson.encode(s))
end
return 1
`)

// touchSeenBatchScript atomically updates lastSeenAt on many active
// sessions in one round-trip. KEYS are active keys; ARGV[1] is the TTL
// in ms (or an empty string to preserve each key's existing TTL); ARGV[i+1] is the
// lastSeenAt for KEYS[i]. Missing keys are skipped silently (evicted
// concurrently). Used by the coordinator's batched seen-flusher (WS-1b).
var touchSeenBatchScript = redis.NewScript(luaDropEmptyArrays + `
local ttl = ARGV[1]
for i = 1, #KEYS do
  local v = redis.call('GET', KEYS[i])
  if v then
    local s = cjson.decode(v)
    s['lastSeenAt'] = tonumber(ARGV[i+1])
    drop_empty_scope(s)
    if ttl ~= '' then
      redis.call('SET', KEYS[i], cjson.encode(s), 'PX', ttl)
    else
      local pttl = redis.call('PTTL', KEYS[i])
      if pttl and pttl > 0 then
        redis.call('SET', KEYS[i], cjson.encode(s), 'PX', pttl)
      else
        redis.call('SET', KEYS[i], cjson.encode(s))
      end
    end
  end
end
return #KEYS
`)

// updateSessionScopeScript atomically rewrites the vehicle scope on an
// active session while preserving its TTL (sticky sessions keep their
// idle expiry). Returns 1 when the session existed, 0 otherwise.
var updateSessionScopeScript = redis.NewScript(luaDropEmptyArrays + `
local v = redis.call('GET', KEYS[1])
if v == false then return 0 end
local s = cjson.decode(v)
s['vehicleIds'] = cjson.decode(ARGV[1])
s['allowedAddrs'] = cjson.decode(ARGV[2])
s['allowAllVehicles'] = (ARGV[3] == '1')
drop_empty_scope(s)
local ttl = redis.call('PTTL', KEYS[1])
if ttl and ttl > 0 then
  redis.call('SET', KEYS[1], cjson.encode(s), 'PX', ttl)
else
  redis.call('SET', KEYS[1], cjson.encode(s))
end
return 1
`)

// Store is a Redis-backed remote pairing session store.
type Store struct {
	client *redis.Client
	mu     sync.Mutex
	rng    *rand.Rand
}

// NewStore returns a store backed by client.
func NewStore(client *redis.Client) *Store {
	return &Store{client: client, rng: rand.New(rand.NewSource(time.Now().UnixNano()))}
}

// CreateZ21PairingRequest generates a unique CV3/CV4 pair and stores a Z21 pending req.
func (s *Store) CreateZ21PairingRequest(ctx context.Context, in CreateZ21PairingInput) (contract.RemotePendingWire, error) {
	if err := s.clearUserPending(ctx, in.LayoutID, in.CommandStationID, in.UserID); err != nil {
		return contract.RemotePendingWire{}, err
	}

	dedupKey := contract.RemotePairingReqDedupKey(in.LayoutID, in.CommandStationID, contract.RemoteProtocolZ21)
	now := contract.NowMS()

	for attempt := 0; attempt < maxPairGenerationAttempts; attempt++ {
		s.mu.Lock()
		cv3 := contract.RandomPairingCV(s.rng)
		cv4 := contract.RandomPairingCV(s.rng)
		s.mu.Unlock()
		label := contract.Z21PairLabel(cv3, cv4)
		reqID := contract.Z21PairReqID(cv3, cv4)

		added, err := s.client.SAdd(ctx, dedupKey, label).Result()
		if err != nil {
			return contract.RemotePendingWire{}, err
		}
		if added == 0 {
			continue
		}

		req := contract.RemotePendingWire{
			LayoutID:         in.LayoutID,
			CommandStationID: in.CommandStationID,
			Protocol:         contract.RemoteProtocolZ21,
			UserID:           in.UserID,
			UserLogin:        in.UserLogin,
			ReqID:            reqID,
			DisplayLabel:     contract.Z21PairingDisplayLabel(cv3, cv4),
			VehicleIDs:       append([]string(nil), in.VehicleIDs...),
			AllowedAddrs:     append([]uint16(nil), in.AllowedAddrs...),
			AllowAllVehicles: in.AllowAllVehicles,
			HandsetBrakeSecs: contract.NormaliseHandsetBrakeSecs(in.HandsetBrakeSecs),
			CreatedAt:        now,
			PairingCV3:       cv3,
			PairingCV4:       cv4,
		}
		payload, err := contract.MarshalRemotePending(req)
		if err != nil {
			_, _ = s.client.SRem(ctx, dedupKey, label).Result()
			return contract.RemotePendingWire{}, err
		}

		reqKey := contract.RemotePairingReqKey(in.LayoutID, in.CommandStationID, reqID)
		reqByUserKey := contract.RemotePairingReqByUserKey(in.LayoutID, in.CommandStationID, in.UserID)
		pipe := s.client.TxPipeline()
		pipe.Set(ctx, reqKey, payload, contract.RemotePairingReqTTL)
		pipe.Set(ctx, reqByUserKey, reqKey, contract.RemotePairingReqTTL)
		// Refresh the dedup SET TTL so expired pending reqs that were
		// never completed/cancelled do not accumulate labels forever
		// (which would eventually exhaust the 2500-pair space and make
		// pairing impossible). The slack covers the gap between the req
		// TTL and the sweep that reaps expired labels.
		pipe.Expire(ctx, dedupKey, contract.RemotePairingReqTTL+dedupTTLSlack)
		if _, err := pipe.Exec(ctx); err != nil {
			_, _ = s.client.SRem(ctx, dedupKey, label).Result()
			return contract.RemotePendingWire{}, err
		}
		return req, nil
	}
	return contract.RemotePendingWire{}, ErrDuplicatePair
}

// CreateZ21PairingInput carries the user-selected vehicle scope for Z21 pairing.
type CreateZ21PairingInput struct {
	LayoutID         uint
	CommandStationID uint
	UserID           uint
	UserLogin        string
	VehicleIDs       []string
	AllowedAddrs     []uint16
	AllowAllVehicles bool
	HandsetBrakeSecs uint
}

// CreateWithrottlePairingInput carries the user-selected vehicle scope for WiThrottle pairing.
type CreateWithrottlePairingInput struct {
	LayoutID         uint
	CommandStationID uint
	UserID           uint
	UserLogin        string
	VehicleIDs       []string
	AllowedAddrs     []uint16
	AllowAllVehicles bool
	HandsetBrakeSecs uint
}

// CreateWithrottlePairingRequest generates a unique 6-digit code and stores a WiThrottle pending req.
func (s *Store) CreateWithrottlePairingRequest(ctx context.Context, in CreateWithrottlePairingInput) (contract.RemotePendingWire, error) {
	if err := s.clearUserPending(ctx, in.LayoutID, in.CommandStationID, in.UserID); err != nil {
		return contract.RemotePendingWire{}, err
	}

	dedupKey := contract.RemotePairingReqDedupKey(in.LayoutID, in.CommandStationID, contract.RemoteProtocolWithrottle)
	now := contract.NowMS()

	for attempt := 0; attempt < maxPairGenerationAttempts; attempt++ {
		s.mu.Lock()
		code := contract.RandomPairingCode(s.rng)
		s.mu.Unlock()
		label := contract.WithrottlePairLabel(code)
		reqID := contract.WithrottlePairReqID(code)

		added, err := s.client.SAdd(ctx, dedupKey, label).Result()
		if err != nil {
			return contract.RemotePendingWire{}, err
		}
		if added == 0 {
			continue
		}

		req := contract.RemotePendingWire{
			LayoutID:         in.LayoutID,
			CommandStationID: in.CommandStationID,
			Protocol:         contract.RemoteProtocolWithrottle,
			UserID:           in.UserID,
			UserLogin:        in.UserLogin,
			ReqID:            reqID,
			DisplayLabel:     contract.WithrottlePairingDisplayLabel(code),
			VehicleIDs:       append([]string(nil), in.VehicleIDs...),
			AllowedAddrs:     append([]uint16(nil), in.AllowedAddrs...),
			AllowAllVehicles: in.AllowAllVehicles,
			HandsetBrakeSecs: contract.NormaliseHandsetBrakeSecs(in.HandsetBrakeSecs),
			CreatedAt:        now,
			PairingCode:      code,
		}
		payload, err := contract.MarshalRemotePending(req)
		if err != nil {
			_, _ = s.client.SRem(ctx, dedupKey, label).Result()
			return contract.RemotePendingWire{}, err
		}

		reqKey := contract.RemotePairingReqKey(in.LayoutID, in.CommandStationID, reqID)
		reqByUserKey := contract.RemotePairingReqByUserKey(in.LayoutID, in.CommandStationID, in.UserID)
		pipe := s.client.TxPipeline()
		pipe.Set(ctx, reqKey, payload, contract.RemotePairingReqTTL)
		pipe.Set(ctx, reqByUserKey, reqKey, contract.RemotePairingReqTTL)
		pipe.Expire(ctx, dedupKey, contract.RemotePairingReqTTL+dedupTTLSlack)
		if _, err := pipe.Exec(ctx); err != nil {
			_, _ = s.client.SRem(ctx, dedupKey, label).Result()
			return contract.RemotePendingWire{}, err
		}
		return req, nil
	}
	return contract.RemotePendingWire{}, ErrDuplicatePair
}

// GetPendingByUser returns the user's current pending pairing request, if any.
func (s *Store) GetPendingByUser(ctx context.Context, layoutID, commandStationID, userID uint) (contract.RemotePendingWire, bool, error) {
	reqByUserKey := contract.RemotePairingReqByUserKey(layoutID, commandStationID, userID)
	reqKey, err := s.client.Get(ctx, reqByUserKey).Result()
	if err == redis.Nil {
		return contract.RemotePendingWire{}, false, nil
	}
	if err != nil {
		return contract.RemotePendingWire{}, false, err
	}
	raw, err := s.client.Get(ctx, reqKey).Result()
	if err == redis.Nil {
		_, _ = s.client.Del(ctx, reqByUserKey).Result()
		return contract.RemotePendingWire{}, false, nil
	}
	if err != nil {
		return contract.RemotePendingWire{}, false, err
	}
	req, err := contract.UnmarshalRemotePending([]byte(raw))
	if err != nil {
		return contract.RemotePendingWire{}, false, err
	}
	return req, true, nil
}

// GetActiveByClientKey loads one paired session.
func (s *Store) GetActiveByClientKey(ctx context.Context, layoutID, commandStationID uint, clientKey string) (contract.RemoteSessionWire, bool, error) {
	raw, err := s.client.Get(ctx, contract.RemotePairingActiveKey(layoutID, commandStationID, clientKey)).Result()
	if err == redis.Nil {
		return contract.RemoteSessionWire{}, false, nil
	}
	if err != nil {
		return contract.RemoteSessionWire{}, false, err
	}
	active, err := contract.UnmarshalRemoteSession([]byte(raw))
	if err != nil {
		return contract.RemoteSessionWire{}, false, err
	}
	return active, true, nil
}

// GetActiveByClientKeyTTL loads a paired session and its remaining Redis TTL.
func (s *Store) GetActiveByClientKeyTTL(ctx context.Context, layoutID, commandStationID uint, clientKey string) (contract.RemoteSessionWire, time.Duration, bool, error) {
	key := contract.RemotePairingActiveKey(layoutID, commandStationID, clientKey)
	pipe := s.client.Pipeline()
	get := pipe.Get(ctx, key)
	pttl := pipe.PTTL(ctx, key)
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, redis.Nil) {
		return contract.RemoteSessionWire{}, 0, false, err
	}
	raw, err := get.Result()
	if errors.Is(err, redis.Nil) {
		return contract.RemoteSessionWire{}, 0, false, nil
	}
	if err != nil {
		return contract.RemoteSessionWire{}, 0, false, err
	}
	active, err := contract.UnmarshalRemoteSession([]byte(raw))
	if err != nil {
		return contract.RemoteSessionWire{}, 0, false, err
	}
	ttl, err := pttl.Result()
	if err != nil || ttl < 0 {
		return active, 0, true, nil
	}
	return active, ttl, true, nil
}

// ListActive returns every paired session on one command station, connected or
// not, oldest pairing first.
func (s *Store) ListActive(ctx context.Context, layoutID, commandStationID uint) ([]contract.RemoteSessionWire, error) {
	pattern := contract.RemotePairingActiveKeyPrefix(layoutID, commandStationID) + "*"
	seen := make(map[string]struct{})
	var keys []string
	iter := s.client.Scan(ctx, 0, pattern, scanCount).Iterator()
	for iter.Next(ctx) {
		key := iter.Val()
		if _, dup := seen[key]; dup { // SCAN may return a key twice
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	if err := iter.Err(); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, nil
	}
	values, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	out := make([]contract.RemoteSessionWire, 0, len(values))
	for _, v := range values {
		raw, ok := v.(string)
		if !ok { // expired between SCAN and MGET
			continue
		}
		active, err := contract.UnmarshalRemoteSession([]byte(raw))
		if err != nil {
			return nil, err
		}
		out = append(out, active)
	}
	slices.SortFunc(out, func(a, b contract.RemoteSessionWire) int {
		return cmp.Or(cmp.Compare(a.PairedAt, b.PairedAt), cmp.Compare(a.ClientKey, b.ClientKey))
	})
	return out, nil
}

// ListActiveByUser returns the user's paired sessions on one command station.
func (s *Store) ListActiveByUser(ctx context.Context, layoutID, commandStationID, userID uint) ([]contract.RemoteSessionWire, error) {
	all, err := s.ListActive(ctx, layoutID, commandStationID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(a contract.RemoteSessionWire) bool { return a.UserID != userID }), nil
}

// CreateSession pairs a handset without a code. It replaces an earlier session of
// the same handset, whoever it belonged to.
func (s *Store) CreateSession(ctx context.Context, layoutID, commandStationID uint, active contract.RemoteSessionWire) error {
	payload, err := contract.MarshalRemoteSession(active)
	if err != nil {
		return err
	}
	key := contract.RemotePairingActiveKey(layoutID, commandStationID, active.ClientKey)
	return s.client.Set(ctx, key, payload, contract.RemoteStickySessionIdle).Err()
}

// DescribeSession records the name and address of a connected handset. Empty
// values are left as they are; a missing session is not an error.
func (s *Store) DescribeSession(ctx context.Context, layoutID, commandStationID uint, clientKey, name, ip string) error {
	key := contract.RemotePairingActiveKey(layoutID, commandStationID, clientKey)
	return describeSessionScript.Run(ctx, s.client, []string{key}, name, ip).Err()
}

// CompletePairing atomically promotes a pending req to an active session.
func (s *Store) CompletePairing(ctx context.Context, layoutID, commandStationID uint, reqID, clientKey string, pairedAt int64, dedupLabel string) (contract.RemoteSessionWire, bool, error) {
	reqKey := contract.RemotePairingReqKey(layoutID, commandStationID, reqID)
	raw, err := s.client.Get(ctx, reqKey).Result()
	if err == redis.Nil {
		return contract.RemoteSessionWire{}, false, nil
	}
	if err != nil {
		return contract.RemoteSessionWire{}, false, err
	}
	req, err := contract.UnmarshalRemotePending([]byte(raw))
	if err != nil {
		return contract.RemoteSessionWire{}, false, err
	}

	active := contract.RemoteSessionWire{
		Protocol:         req.Protocol,
		UserID:           req.UserID,
		UserLogin:        req.UserLogin,
		VehicleIDs:       append([]string(nil), req.VehicleIDs...),
		AllowedAddrs:     append([]uint16(nil), req.AllowedAddrs...),
		AllowAllVehicles: req.AllowAllVehicles,
		PairedAt:         pairedAt,
		PairingCV3:       req.PairingCV3,
		PairingCV4:       req.PairingCV4,
		PairingCode:      req.PairingCode,
		LastSeenAt:       pairedAt,
		ClientKey:        clientKey,
		HandsetBrakeSecs: contract.NormaliseHandsetBrakeSecs(req.HandsetBrakeSecs),
	}
	payload, err := contract.MarshalRemoteSession(active)
	if err != nil {
		return contract.RemoteSessionWire{}, false, err
	}

	sessionTTL := strconv.FormatInt(contract.RemoteStickySessionIdle.Milliseconds(), 10)

	dedupKey := ""
	if req.Protocol != "" && dedupLabel != "" {
		dedupKey = contract.RemotePairingReqDedupKey(layoutID, commandStationID, req.Protocol)
	}

	completed, err := completePairingScript.Run(
		ctx,
		s.client,
		[]string{
			reqKey,
			contract.RemotePairingActiveKey(layoutID, commandStationID, clientKey),
			contract.RemotePairingReqByUserKey(layoutID, commandStationID, req.UserID),
			dedupKey,
		},
		dedupLabel,
		string(payload),
		sessionTTL,
	).Bool()
	if err != nil || !completed {
		return contract.RemoteSessionWire{}, false, err
	}
	return active, true, nil
}

// PairViaCV3CV4 completes Z21 pairing from CV3/CV4 values.
func (s *Store) PairViaCV3CV4(ctx context.Context, layoutID, commandStationID uint, pairingCV3, pairingCV4 int, clientKey string, pairedAt int64) (contract.RemoteSessionWire, bool, error) {
	if !contract.ValidPairingCV(pairingCV3) || !contract.ValidPairingCV(pairingCV4) {
		return contract.RemoteSessionWire{}, false, ErrInvalidPairingCV
	}
	reqID := contract.Z21PairReqID(pairingCV3, pairingCV4)
	label := contract.Z21PairLabel(pairingCV3, pairingCV4)
	return s.CompletePairing(ctx, layoutID, commandStationID, reqID, clientKey, pairedAt, label)
}

// PairViaWithrottleCode completes WiThrottle pairing from a 6-digit code.
func (s *Store) PairViaWithrottleCode(ctx context.Context, layoutID, commandStationID uint, code, clientKey string, pairedAt int64) (contract.RemoteSessionWire, bool, error) {
	if !contract.ValidWithrottleCode(code) {
		return contract.RemoteSessionWire{}, false, errors.New("remotepairing: invalid withrottle pairing code")
	}
	reqID := contract.WithrottlePairReqID(code)
	label := contract.WithrottlePairLabel(code)
	return s.CompletePairing(ctx, layoutID, commandStationID, reqID, clientKey, pairedAt, label)
}

// TouchSeen updates lastSeenAt for a paired client atomically and refreshes
// the session TTL. When sessionTTL > 0 it is applied (sticky idle window);
// otherwise the existing TTL is preserved. The update runs inside Lua to
// avoid racing with concurrent UpdateSessionScope writes.
func (s *Store) TouchSeen(ctx context.Context, layoutID, commandStationID uint, clientKey string, lastSeenAt int64, sessionTTL time.Duration) error {
	key := contract.RemotePairingActiveKey(layoutID, commandStationID, clientKey)
	ttlArg := ""
	if sessionTTL > 0 {
		ttlArg = strconv.FormatInt(sessionTTL.Milliseconds(), 10)
	}
	res, err := touchSeenScript.Run(
		ctx,
		s.client,
		[]string{key},
		lastSeenAt,
		ttlArg,
	).Int()
	if err != nil {
		if err == redis.Nil {
			return nil
		}
		return err
	}
	_ = res
	return nil
}

// TouchSeenBatch updates lastSeenAt for many paired clients in one
// round-trip and refreshes their TTLs. When ttl > 0 it is applied to
// every key (sticky idle window); otherwise each key's existing TTL is
// preserved. Used by the coordinator's batched seen-flusher (WS-1b) to
// replace a per-packet Redis SET.
func (s *Store) TouchSeenBatch(ctx context.Context, layoutID, commandStationID uint, clientKeys []string, lastSeenAt []int64, ttl time.Duration) error {
	if len(clientKeys) == 0 {
		return nil
	}
	if len(clientKeys) != len(lastSeenAt) {
		return fmt.Errorf("remotepairing: clientKeys and lastSeenAt length mismatch: %d vs %d", len(clientKeys), len(lastSeenAt))
	}
	keys := make([]string, len(clientKeys))
	for i, ck := range clientKeys {
		keys[i] = contract.RemotePairingActiveKey(layoutID, commandStationID, ck)
	}
	ttlArg := ""
	if ttl > 0 {
		ttlArg = strconv.FormatInt(ttl.Milliseconds(), 10)
	}
	args := make([]any, 0, 1+len(lastSeenAt))
	args = append(args, ttlArg)
	for _, ts := range lastSeenAt {
		args = append(args, ts)
	}
	if _, err := touchSeenBatchScript.Run(ctx, s.client, keys, args...).Int(); err != nil && err != redis.Nil {
		return err
	}
	return nil
}

// UpdateSessionScope changes vehicle scope on an active session without
// re-pairing. The rewrite is atomic (Lua) and preserves the existing TTL so
// sticky sessions do not lose their idle expiry on a PATCH.
func (s *Store) UpdateSessionScope(ctx context.Context, layoutID, commandStationID uint, clientKey string, vehicleIDs []string, allowedAddrs []uint16, allowAll bool) (contract.RemoteSessionWire, bool, error) {
	// Normalise nil slices to empty so cjson stores `[]` rather than
	// dropping the field entirely (cjson.decode("null") yields nil,
	// which would delete the key from the Lua table).
	if vehicleIDs == nil {
		vehicleIDs = []string{}
	}
	if allowedAddrs == nil {
		allowedAddrs = []uint16{}
	}
	key := contract.RemotePairingActiveKey(layoutID, commandStationID, clientKey)
	vehicleJSON, err := json.Marshal(vehicleIDs)
	if err != nil {
		return contract.RemoteSessionWire{}, false, err
	}
	addrsJSON, err := json.Marshal(allowedAddrs)
	if err != nil {
		return contract.RemoteSessionWire{}, false, err
	}
	allowArg := "0"
	if allowAll {
		allowArg = "1"
	}
	updated, err := updateSessionScopeScript.Run(ctx, s.client, []string{key}, string(vehicleJSON), string(addrsJSON), allowArg).Int()
	if err != nil {
		if err == redis.Nil {
			return contract.RemoteSessionWire{}, false, nil
		}
		return contract.RemoteSessionWire{}, false, err
	}
	if updated == 0 {
		return contract.RemoteSessionWire{}, false, nil
	}
	active, ok, err := s.GetActiveByClientKey(ctx, layoutID, commandStationID, clientKey)
	if err != nil || !ok {
		return contract.RemoteSessionWire{}, false, err
	}
	return active, true, nil
}

// Unpair removes one active session. A missing session is not an error.
func (s *Store) Unpair(ctx context.Context, layoutID, commandStationID uint, clientKey string) error {
	return s.client.Del(ctx, contract.RemotePairingActiveKey(layoutID, commandStationID, clientKey)).Err()
}

// CancelPendingPairing removes the user's pending pairing request, if any.
func (s *Store) CancelPendingPairing(ctx context.Context, layoutID, commandStationID, userID uint) error {
	return s.clearUserPending(ctx, layoutID, commandStationID, userID)
}

func (s *Store) clearUserPending(ctx context.Context, layoutID, commandStationID, userID uint) error {
	req, ok, err := s.GetPendingByUser(ctx, layoutID, commandStationID, userID)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	reqKey := contract.RemotePairingReqKey(layoutID, commandStationID, req.ReqID)
	pipe := s.client.TxPipeline()
	pipe.Del(ctx, reqKey)
	pipe.Del(ctx, contract.RemotePairingReqByUserKey(layoutID, commandStationID, userID))
	if req.Protocol == contract.RemoteProtocolZ21 && req.PairingCV3 != 0 && req.PairingCV4 != 0 {
		label := contract.Z21PairLabel(req.PairingCV3, req.PairingCV4)
		pipe.SRem(ctx, contract.RemotePairingReqDedupKey(layoutID, commandStationID, req.Protocol), label)
	}
	if req.Protocol == contract.RemoteProtocolWithrottle && req.PairingCode != "" {
		pipe.SRem(ctx, contract.RemotePairingReqDedupKey(layoutID, commandStationID, req.Protocol), contract.WithrottlePairLabel(req.PairingCode))
	}
	_, err = pipe.Exec(ctx)
	return err
}

// PendingExpiresAt returns the absolute expiry for a pending req.
func PendingExpiresAt(req contract.RemotePendingWire) time.Time {
	return time.UnixMilli(req.CreatedAt).UTC().Add(contract.RemotePairingReqTTL)
}

// ClientKeyFromAddr formats a Z21 endpoint without protocol prefix (legacy helper).
func ClientKeyFromAddr(ip string, port int) string {
	return fmt.Sprintf("%s:%d", ip, port)
}

// GetClientsSnapshot reads the latest handset presence snapshot written by dcc-bus.
func (s *Store) GetClientsSnapshot(ctx context.Context, layoutID, commandStationID uint) (contract.RemoteClientsSnapshotWire, bool, error) {
	raw, err := s.client.Get(ctx, contract.RemoteClientsSnapshotKey(layoutID, commandStationID)).Result()
	if err == redis.Nil {
		return contract.RemoteClientsSnapshotWire{}, false, nil
	}
	if err != nil {
		return contract.RemoteClientsSnapshotWire{}, false, err
	}
	snap, err := contract.UnmarshalRemoteClientsSnapshot([]byte(raw))
	if err != nil {
		return contract.RemoteClientsSnapshotWire{}, false, err
	}
	return snap, true, nil
}

// PublishSessionSync notifies dcc-bus daemons that a REST mutation changed
// an active handset session (unpair or scope update) so they can re-sync
// the affected client's in-process state without per-packet Redis reads.
// The caller is loco-server (server/cmd); daemon-side evictions do NOT
// publish (they already own the in-process state).
func (s *Store) PublishSessionSync(ctx context.Context, layoutID, commandStationID uint, clientKey, action string) error {
	if clientKey == "" {
		return nil
	}
	payload, err := contract.MarshalRemoteSessionSync(contract.RemoteSessionSyncEventWire{
		LayoutID:         layoutID,
		CommandStationID: commandStationID,
		ClientKey:        clientKey,
		Action:           action,
	})
	if err != nil {
		return err
	}
	return s.client.Publish(ctx, contract.RemoteSessionSyncChannel(layoutID, commandStationID), payload).Err()
}

// SubscribeSessionSync opens a pub/sub subscription on the per-CS sync
// channel. The returned *redis.PubSub MUST be Close'd by the caller.
func (s *Store) SubscribeSessionSync(ctx context.Context, layoutID, commandStationID uint) (*redis.PubSub, error) {
	sub := s.client.Subscribe(ctx, contract.RemoteSessionSyncChannel(layoutID, commandStationID))
	if _, err := sub.Receive(ctx); err != nil {
		_ = sub.Close()
		return nil, err
	}
	return sub, nil
}
