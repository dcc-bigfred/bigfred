package cmd

import (
	"context"
	"time"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotes/inbound"
)

// handsetOnlineWindow is how recent the last packet of a handset must be. A Z21
// handset may stay silent for 60 s, and the presence snapshot outlives dcc-bus.
const handsetOnlineWindow = 90 * time.Second

// Handset is one row of the handset lists. REST and the websocket send it as is.
// It never carries a pairing code, which keeps working as a key to the session.
type Handset struct {
	// ClientKey identifies the handset on its command station.
	ClientKey string `json:"clientKey"`
	// UUID is set for handsets that have one (LongFred).
	UUID             string `json:"uuid,omitempty"`
	CommandStationID uint   `json:"commandStationId"`
	Protocol         string `json:"protocol"`
	// Paired is false for a connected handset that nobody has paired.
	Paired     bool   `json:"paired"`
	UserID     uint   `json:"userId,omitempty"`
	UserLogin  string `json:"userLogin,omitempty"`
	Name       string `json:"name,omitempty"`
	Hostname   string `json:"hostname,omitempty"`
	IP         string `json:"ip,omitempty"`
	Online     bool   `json:"online"`
	IdleBraked bool   `json:"idleBraked"`
	PairedAt   int64  `json:"pairedAt,omitempty"`
	// ByCode is true when a pairing code made this session, not a registration.
	// The page that shows the code waits for such a handset.
	ByCode           bool                      `json:"byCode"`
	LastSeenAt       int64                     `json:"lastSeenAt"`
	ExpiresAt        int64                     `json:"expiresAt,omitempty"`
	AllowAllVehicles bool                      `json:"allowAllVehicles"`
	AllowedVehicles  []RemoteVehicleRef        `json:"allowedVehicles"`
	HandsetBrakeSecs uint                      `json:"handsetBrakeSecs,omitempty"`
	Report           *contract.HandsetReport   `json:"report,omitempty"`
	ReportedAt       int64                     `json:"reportedAt,omitempty"`
	Ping             *contract.HandsetPingWire `json:"ping,omitempty"`
}

// ListStationHandsets returns every handset known on one command station: the
// paired ones, connected or not, and the connected ones nobody has paired.
func (s *Remote) ListStationHandsets(ctx context.Context, layoutID, csID uint) ([]Handset, error) {
	sessions, err := s.cfg.Pairing.ListActive(ctx, layoutID, csID)
	if err != nil {
		return nil, err
	}
	snap, _, err := s.cfg.Pairing.GetClientsSnapshot(ctx, layoutID, csID)
	if err != nil {
		return nil, err
	}
	present := make(map[string]contract.RemoteClientWire, len(snap.Clients))
	for _, c := range snap.Clients {
		present[c.ClientKey] = c
	}
	roster, err := s.rosterForScopes(ctx, layoutID, sessions)
	if err != nil {
		return nil, err
	}

	out := make([]Handset, 0, len(sessions)+len(snap.Clients))
	for _, sess := range sessions {
		h := Handset{
			ClientKey:        sess.ClientKey,
			Protocol:         sess.Protocol,
			Paired:           true,
			UserID:           sess.UserID,
			UserLogin:        sess.UserLogin,
			Name:             sess.Name,
			IP:               sess.IP,
			PairedAt:         sess.PairedAt,
			ByCode:           sess.PairingCode != "" || sess.PairingCV3 != 0,
			LastSeenAt:       sess.LastSeenAt,
			AllowAllVehicles: sess.AllowAllVehicles,
			AllowedVehicles:  vehicleRefs(roster, sess.VehicleIDs),
			HandsetBrakeSecs: contract.NormaliseHandsetBrakeSecs(sess.HandsetBrakeSecs),
		}
		if sess.Protocol == contract.RemoteProtocolWithrottle {
			h.ExpiresAt = sess.LastSeenAt + contract.RemoteStickySessionIdle.Milliseconds()
		}
		if c, ok := present[sess.ClientKey]; ok {
			h.applyPresence(c)
			delete(present, sess.ClientKey)
		}
		out = append(out, h)
	}
	for _, c := range snap.Clients {
		if _, unpaired := present[c.ClientKey]; !unpaired {
			continue
		}
		h := Handset{ClientKey: c.ClientKey, Protocol: c.Protocol, AllowedVehicles: []RemoteVehicleRef{}}
		h.applyPresence(c)
		if h.Online {
			out = append(out, h)
		}
	}
	for i := range out {
		out[i].CommandStationID = csID
		out[i].UUID = handsetUUID(out[i].ClientKey)
	}
	if err := s.addMeasurements(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (h *Handset) applyPresence(c contract.RemoteClientWire) {
	h.LastSeenAt = max(h.LastSeenAt, c.LastSeenAt)
	h.Online = contract.NowMS()-c.LastSeenAt < handsetOnlineWindow.Milliseconds()
	h.IdleBraked = c.IdleBraked
	if c.IP != "" {
		h.IP = c.IP
	}
	if c.SessionExpiresAt != 0 {
		h.ExpiresAt = c.SessionExpiresAt
	}
}

// addMeasurements joins the reports and ICMP results.
func (s *Remote) addMeasurements(ctx context.Context, handsets []Handset) error {
	var uuids, ips []string
	for _, h := range handsets {
		if h.UUID != "" {
			uuids = append(uuids, h.UUID)
		}
		if h.IP != "" {
			ips = append(ips, h.IP)
		}
	}
	reports, err := s.cfg.Pairing.Reports(ctx, uuids)
	if err != nil {
		return err
	}
	pings, err := s.cfg.Pairing.Pings(ctx, ips)
	if err != nil {
		return err
	}
	for i := range handsets {
		h := &handsets[i]
		// An unpaired handset is nobody's: do not show what it once reported.
		if r, ok := reports[h.UUID]; ok && h.Paired {
			h.Report = &r.HandsetReport
			h.ReportedAt = r.ReportedAt
			h.Hostname = r.Hostname
			if r.Name != "" {
				h.Name = r.Name
			}
		}
		if p, ok := pings[h.IP]; ok {
			h.Ping = &p
		}
	}
	return nil
}

// ListLayoutHandsets is ListStationHandsets for every station of the layout.
func (s *Remote) ListLayoutHandsets(ctx context.Context, layoutID uint) ([]Handset, error) {
	ids, err := s.StationIDs(ctx, layoutID)
	if err != nil {
		return nil, err
	}
	out := []Handset{}
	for _, csID := range ids {
		handsets, err := s.ListStationHandsets(ctx, layoutID, csID)
		if err != nil {
			return nil, err
		}
		out = append(out, handsets...)
	}
	return out, nil
}

// StationIDs returns the command stations of the layout.
func (s *Remote) StationIDs(ctx context.Context, layoutID uint) ([]uint, error) {
	return s.cfg.LayoutCS.CommandStationIDsForLayout(ctx, layoutID)
}

// MyHandsets picks one user's part out of a station's handsets and adds the
// user's pending code.
func (s *Remote) MyHandsets(ctx context.Context, layoutID, csID, userID uint, station []Handset) (MyHandsets, error) {
	mine := MyHandsets{Handsets: []Handset{}}
	for _, h := range station {
		if h.Paired && h.UserID == userID {
			mine.Handsets = append(mine.Handsets, h)
		}
	}
	pending, ok, err := s.cfg.Pairing.GetPendingByUser(ctx, layoutID, csID, userID)
	if err != nil {
		return MyHandsets{}, err
	}
	if ok {
		mine.Pending = &pending
	}
	return mine, nil
}

// rosterForScopes loads the roster only when a session is limited to vehicles.
func (s *Remote) rosterForScopes(ctx context.Context, layoutID uint, sessions []contract.RemoteSessionWire) (map[string]RosterVehicleEntry, error) {
	for _, sess := range sessions {
		if len(sess.VehicleIDs) == 0 {
			continue
		}
		rows, err := s.cfg.Roster.ListVehicles(ctx, layoutID)
		if err != nil {
			return nil, err
		}
		return rosterByID(rows), nil
	}
	return nil, nil
}

// handsetUUID is the UUID inside a WiThrottle client key, "" for other clients.
func handsetUUID(clientKey string) string {
	protocol, endpoint := inbound.ParseClientKey(clientKey)
	if protocol == contract.RemoteProtocolWithrottle && contract.ValidHandsetUUID(endpoint) {
		return endpoint
	}
	return ""
}
