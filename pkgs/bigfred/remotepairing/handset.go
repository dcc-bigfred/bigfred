package remotepairing

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
)

// SaveReport stores the last status report of a handset.
func (s *Store) SaveReport(ctx context.Context, handsetUUID string, report contract.HandsetReportWire) error {
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	return s.client.Set(ctx, contract.HandsetReportKey(handsetUUID), raw, contract.HandsetReportTTL).Err()
}

// Reports returns the stored reports by handset UUID; unknown ones are absent.
func (s *Store) Reports(ctx context.Context, handsetUUIDs []string) (map[string]contract.HandsetReportWire, error) {
	return loadJSON[contract.HandsetReportWire](ctx, s, handsetUUIDs, contract.HandsetReportKey)
}

// SavePing stores an ICMP result for ip. rtt 0 means no answer, which keeps the
// time of the last reply.
func (s *Store) SavePing(ctx context.Context, ip string, rtt, interval time.Duration) error {
	ping := contract.HandsetPingWire{RTTMicros: rtt.Microseconds(), At: contract.NowMS()}
	if rtt > 0 {
		ping.LastReplyAt = ping.At
	} else {
		prev, err := s.Pings(ctx, []string{ip})
		if err != nil {
			return err
		}
		ping.LastReplyAt = prev[ip].LastReplyAt
	}
	raw, err := json.Marshal(ping)
	if err != nil {
		return err
	}
	return s.client.Set(ctx, contract.HandsetPingKey(ip), raw, contract.HandsetPingTTL(interval)).Err()
}

// Pings returns the stored ICMP results by IP; unknown ones are absent.
func (s *Store) Pings(ctx context.Context, ips []string) (map[string]contract.HandsetPingWire, error) {
	return loadJSON[contract.HandsetPingWire](ctx, s, ips, contract.HandsetPingKey)
}

// loadJSON reads one JSON value per id in a single round trip.
func loadJSON[T any](ctx context.Context, s *Store, ids []string, key func(string) string) (map[string]T, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = key(id)
	}
	values, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	out := make(map[string]T, len(ids))
	for i, v := range values {
		raw, ok := v.(string)
		if !ok {
			continue
		}
		var parsed T
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			return nil, err
		}
		out[ids[i]] = parsed
	}
	return out, nil
}
