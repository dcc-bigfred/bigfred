package cmd

import (
	"context"
	"errors"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotepairing"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/domain"
	svcerrors "github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/errors"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/repo"
)

// RemoteConfig wires the handset service.
type RemoteConfig struct {
	Pairing  *remotepairing.Store
	Stations *repo.CommandStations
	LayoutCS *repo.LayoutCommandStations
	Roster   *LayoutRoster
	Snapshot *LayoutRosterSnapshot
	Layouts  *Layout
	Auth     *Auth
	// TokenSecret signs the report tokens of handsets.
	TokenSecret []byte
}

// Remote manages the handsets of every protocol: pairing from the web UI (this
// file), the handset API (remote_api.go) and what is shown (remote_view.go).
type Remote struct {
	cfg     RemoteConfig
	changed func(layoutID, csID uint)
}

// NewRemote returns the handset service.
func NewRemote(cfg RemoteConfig) *Remote {
	return &Remote{cfg: cfg, changed: func(uint, uint) {}}
}

// SetChangeNotifier registers who is told when this service changes a handset.
// Call it before serving requests.
func (s *Remote) SetChangeNotifier(fn func(layoutID, csID uint)) { s.changed = fn }

// RemoteProtocolInfo describes one available inbound protocol on a CS.
type RemoteProtocolInfo struct {
	Protocol string `json:"protocol"`
	Enabled  bool   `json:"enabled"`
}

// RemoteStatus is what the current user sees for one command station.
type RemoteStatus struct {
	AvailableProtocols []RemoteProtocolInfo
	MyHandsets
}

// MyHandsets is the part of RemoteStatus that changes while the page is open.
type MyHandsets struct {
	Pending  *contract.RemotePendingWire
	Handsets []Handset
}

// RemoteStartPairingInput carries vehicle scope for a new pairing code.
type RemoteStartPairingInput struct {
	UserLogin        string
	VehicleIDs       []string
	AllowAllVehicles bool
	HandsetBrakeSecs uint
}

// RemoteUpdateSessionInput updates scope on an active session.
type RemoteUpdateSessionInput struct {
	VehicleIDs       []string
	AllowAllVehicles *bool
	ClientKey        string
}

// GetStatus returns the protocols of the station and the user's handsets.
func (s *Remote) GetStatus(ctx context.Context, layoutID, csID, userID uint) (RemoteStatus, error) {
	cs, err := s.findCommandStation(ctx, layoutID, csID)
	if err != nil {
		return RemoteStatus{}, err
	}
	all, err := s.ListStationHandsets(ctx, layoutID, csID)
	if err != nil {
		return RemoteStatus{}, err
	}
	mine, err := s.MyHandsets(ctx, layoutID, csID, userID, all)
	if err != nil {
		return RemoteStatus{}, err
	}
	return RemoteStatus{
		AvailableProtocols: []RemoteProtocolInfo{
			{Protocol: contract.RemoteProtocolZ21, Enabled: cs.Z21ServerEnabled},
			{Protocol: contract.RemoteProtocolWithrottle, Enabled: cs.WithrottleServerEnabled},
		},
		MyHandsets: mine,
	}, nil
}

// StartPairing creates a pending pairing code for the given protocol.
func (s *Remote) StartPairing(ctx context.Context, layoutID, csID, userID uint, protocol string, in RemoteStartPairingInput) (contract.RemotePendingWire, error) {
	none := contract.RemotePendingWire{}
	cs, err := s.findCommandStation(ctx, layoutID, csID)
	if err != nil {
		return none, err
	}
	if err := protocolEnabled(cs, protocol); err != nil {
		return none, err
	}
	brakeSecs := in.HandsetBrakeSecs
	if brakeSecs == 0 {
		brakeSecs = contract.Z21HandsetBrakeSecsDefault
	} else if !contract.ValidHandsetBrakeSecs(brakeSecs) {
		return none, svcerrors.ErrZ21HandsetBrakeSecsInvalid
	}
	vehicleIDs, addrs, err := s.resolveScope(ctx, layoutID, userID, in.VehicleIDs, in.AllowAllVehicles)
	if err != nil {
		return none, err
	}

	var pending contract.RemotePendingWire
	if protocol == contract.RemoteProtocolZ21 {
		pending, err = s.cfg.Pairing.CreateZ21PairingRequest(ctx, remotepairing.CreateZ21PairingInput{
			LayoutID:         layoutID,
			CommandStationID: csID,
			UserID:           userID,
			UserLogin:        in.UserLogin,
			VehicleIDs:       vehicleIDs,
			AllowedAddrs:     addrs,
			AllowAllVehicles: in.AllowAllVehicles,
			HandsetBrakeSecs: brakeSecs,
		})
	} else {
		pending, err = s.cfg.Pairing.CreateWithrottlePairingRequest(ctx, remotepairing.CreateWithrottlePairingInput{
			LayoutID:         layoutID,
			CommandStationID: csID,
			UserID:           userID,
			UserLogin:        in.UserLogin,
			VehicleIDs:       vehicleIDs,
			AllowedAddrs:     addrs,
			AllowAllVehicles: in.AllowAllVehicles,
			HandsetBrakeSecs: brakeSecs,
		})
	}
	if err != nil {
		return none, err
	}
	s.changed(layoutID, csID)
	return pending, nil
}

func protocolEnabled(cs domain.CommandStation, protocol string) error {
	switch protocol {
	case contract.RemoteProtocolZ21:
		if !cs.Z21ServerEnabled {
			return svcerrors.ErrZ21ServerDisabled
		}
	case contract.RemoteProtocolWithrottle:
		if !cs.WithrottleServerEnabled {
			return svcerrors.ErrWithrottleServerDisabled
		}
	default:
		return svcerrors.ErrRemoteProtocolUnknown
	}
	return nil
}

// CancelPairing deletes the current user's pending pairing code.
func (s *Remote) CancelPairing(ctx context.Context, layoutID, csID, userID uint) error {
	if _, err := s.findCommandStation(ctx, layoutID, csID); err != nil {
		return err
	}
	if err := s.cfg.Pairing.CancelPendingPairing(ctx, layoutID, csID, userID); err != nil {
		return err
	}
	s.changed(layoutID, csID)
	return nil
}

// UpdateSession changes the vehicle scope of one of the user's handsets.
func (s *Remote) UpdateSession(ctx context.Context, layoutID, csID, userID uint, in RemoteUpdateSessionInput) error {
	active, err := s.ownSession(ctx, layoutID, csID, userID, in.ClientKey)
	if err != nil {
		return err
	}
	allowAll := active.AllowAllVehicles
	if in.AllowAllVehicles != nil {
		allowAll = *in.AllowAllVehicles
	}
	vehicleIDs, addrs, err := s.resolveScope(ctx, layoutID, userID, in.VehicleIDs, allowAll)
	if err != nil {
		return err
	}
	_, ok, err := s.cfg.Pairing.UpdateSessionScope(ctx, layoutID, csID, active.ClientKey, vehicleIDs, addrs, allowAll)
	if err != nil {
		return err
	}
	if !ok {
		return svcerrors.ErrRemoteSessionNotFound
	}
	s.announce(ctx, layoutID, csID, active.ClientKey, contract.RemoteSessionSyncScope)
	return nil
}

// Unpair ends the session of one of the user's handsets.
func (s *Remote) Unpair(ctx context.Context, layoutID, csID, userID uint, clientKey string) error {
	active, err := s.ownSession(ctx, layoutID, csID, userID, clientKey)
	if err != nil {
		return err
	}
	return s.unpair(ctx, layoutID, csID, active.ClientKey)
}

// UnpairAny ends the session of any user's handset and returns it, for the audit
// log. The caller checks that the actor is an admin.
func (s *Remote) UnpairAny(ctx context.Context, layoutID, csID uint, clientKey string) (contract.RemoteSessionWire, error) {
	active, err := s.session(ctx, layoutID, csID, clientKey)
	if err != nil {
		return contract.RemoteSessionWire{}, err
	}
	return active, s.unpair(ctx, layoutID, csID, clientKey)
}

func (s *Remote) unpair(ctx context.Context, layoutID, csID uint, clientKey string) error {
	if err := s.cfg.Pairing.Unpair(ctx, layoutID, csID, clientKey); err != nil {
		return err
	}
	s.announce(ctx, layoutID, csID, clientKey, contract.RemoteSessionSyncUnpair)
	return nil
}

// announce passes a session change on to dcc-bus and to the open web pages.
// dcc-bus re-reads sessions now and then, so a lost message only delays it.
func (s *Remote) announce(ctx context.Context, layoutID, csID uint, clientKey, action string) {
	_ = s.cfg.Pairing.PublishSessionSync(ctx, layoutID, csID, clientKey, action)
	s.changed(layoutID, csID)
}

func (s *Remote) session(ctx context.Context, layoutID, csID uint, clientKey string) (contract.RemoteSessionWire, error) {
	if _, err := s.findCommandStation(ctx, layoutID, csID); err != nil {
		return contract.RemoteSessionWire{}, err
	}
	active, ok, err := s.cfg.Pairing.GetActiveByClientKey(ctx, layoutID, csID, clientKey)
	if err != nil {
		return contract.RemoteSessionWire{}, err
	}
	if !ok {
		return contract.RemoteSessionWire{}, svcerrors.ErrRemoteSessionNotFound
	}
	return active, nil
}

func (s *Remote) ownSession(ctx context.Context, layoutID, csID, userID uint, clientKey string) (contract.RemoteSessionWire, error) {
	active, err := s.session(ctx, layoutID, csID, clientKey)
	if err != nil {
		return contract.RemoteSessionWire{}, err
	}
	if active.UserID != userID {
		return contract.RemoteSessionWire{}, svcerrors.ErrRemoteSessionNotFound
	}
	return active, nil
}

func (s *Remote) findCommandStation(ctx context.Context, layoutID, csID uint) (domain.CommandStation, error) {
	if _, err := s.cfg.LayoutCS.Find(ctx, layoutID, csID); err != nil {
		if errors.Is(err, repo.ErrLayoutCommandStationNotFound) {
			return domain.CommandStation{}, svcerrors.ErrZ21CommandStationNotOnLayout
		}
		return domain.CommandStation{}, err
	}
	cs, err := s.cfg.Stations.FindByID(ctx, csID)
	if errors.Is(err, repo.ErrCommandStationNotFound) {
		return domain.CommandStation{}, svcerrors.ErrCommandStationNotFound
	}
	return cs, err
}
