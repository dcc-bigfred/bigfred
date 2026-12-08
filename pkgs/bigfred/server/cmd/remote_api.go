package cmd

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotes/inbound"
	svcerrors "github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/errors"
)

// HandsetRef is how a handset names itself in the handset API: its own UUID and
// the WiThrottle port it is connected to, which tells the command station.
type HandsetRef struct {
	UUID string
	Port uint16
}

func (h HandsetRef) clientKey() string {
	return inbound.ClientKey(contract.RemoteProtocolWithrottle, h.UUID)
}

// HandsetPairing is the outcome of Register and PairWithCode.
type HandsetPairing struct {
	LayoutID uint
	User     AuditActor
	// Created is false when the handset already had this pairing.
	Created bool
	// Token authorises the handset's reports.
	Token string
}

// Register pairs a handset that knows the user's login and PIN. Repeating it
// keeps the session; another user's session on the same handset is replaced.
func (s *Remote) Register(ctx context.Context, ref HandsetRef, login, pin string) (HandsetPairing, error) {
	layoutID, csID, err := s.stationByPort(ctx, ref)
	if err != nil {
		return HandsetPairing{}, err
	}
	identity, err := s.cfg.Auth.Login(ctx, login, pin, layoutID)
	if err != nil {
		return HandsetPairing{LayoutID: layoutID}, err
	}
	active, ok, err := s.cfg.Pairing.GetActiveByClientKey(ctx, layoutID, csID, ref.clientKey())
	if err != nil {
		return HandsetPairing{}, err
	}
	created := !ok || active.UserID != identity.User.ID
	if created {
		now := contract.NowMS()
		active = contract.RemoteSessionWire{
			Protocol:         contract.RemoteProtocolWithrottle,
			UserID:           identity.User.ID,
			UserLogin:        identity.User.Login,
			AllowAllVehicles: true,
			PairedAt:         now,
			LastSeenAt:       now,
			ClientKey:        ref.clientKey(),
			HandsetBrakeSecs: contract.Z21HandsetBrakeSecsDefault,
		}
		if err := s.cfg.Pairing.CreateSession(ctx, layoutID, csID, active); err != nil {
			return HandsetPairing{}, err
		}
	}
	return s.paired(ctx, layoutID, csID, ref, active, created), nil
}

// PairWithCode pairs a handset with a code the user created in the web UI. The
// code keeps working for the handset it paired, so a handset without an account
// can repeat the call after a restart.
func (s *Remote) PairWithCode(ctx context.Context, ref HandsetRef, code string) (HandsetPairing, error) {
	layoutID, csID, err := s.stationByPort(ctx, ref)
	if err != nil {
		return HandsetPairing{}, err
	}
	if !contract.ValidWithrottleCode(code) {
		return HandsetPairing{LayoutID: layoutID}, svcerrors.ErrHandsetPairingCode
	}
	active, ok, err := s.cfg.Pairing.GetActiveByClientKey(ctx, layoutID, csID, ref.clientKey())
	if err != nil {
		return HandsetPairing{}, err
	}
	if ok && active.PairingCode == code {
		return s.paired(ctx, layoutID, csID, ref, active, false), nil
	}
	active, ok, err = s.cfg.Pairing.PairViaWithrottleCode(ctx, layoutID, csID, code, ref.clientKey(), contract.NowMS())
	if err != nil {
		return HandsetPairing{}, err
	}
	if !ok {
		return HandsetPairing{LayoutID: layoutID}, svcerrors.ErrHandsetPairingCode
	}
	return s.paired(ctx, layoutID, csID, ref, active, true), nil
}

// paired announces the session, also an existing one: repeating a call repairs a
// message that dcc-bus missed.
func (s *Remote) paired(ctx context.Context, layoutID, csID uint, ref HandsetRef, active contract.RemoteSessionWire, created bool) HandsetPairing {
	s.announce(ctx, layoutID, csID, active.ClientKey, contract.RemoteSessionSyncPair)
	return HandsetPairing{
		LayoutID: layoutID,
		User:     AuditActor{UserID: active.UserID, Login: active.UserLogin},
		Created:  created,
		Token:    s.reportToken(ref.UUID),
	}
}

// Report stores the status of a paired handset.
func (s *Remote) Report(ctx context.Context, ref HandsetRef, token string, report contract.HandsetReport) error {
	if !hmac.Equal([]byte(token), []byte(s.reportToken(ref.UUID))) {
		return svcerrors.ErrHandsetToken
	}
	layoutID, csID, err := s.stationByPort(ctx, ref)
	if err != nil {
		return err
	}
	_, ok, err := s.cfg.Pairing.GetActiveByClientKey(ctx, layoutID, csID, ref.clientKey())
	if err != nil {
		return err
	}
	if !ok {
		return svcerrors.ErrRemoteSessionNotFound
	}
	if err := s.cfg.Pairing.SaveReport(ctx, ref.UUID, contract.HandsetReportWire{
		HandsetReport: report,
		ReportedAt:    contract.NowMS(),
	}); err != nil {
		return err
	}
	s.changed(layoutID, csID)
	return nil
}

// reportToken is derived from the UUID, so there is nothing to store or rotate.
// It allows posting reports for that handset and nothing else.
func (s *Remote) reportToken(handsetUUID string) string {
	mac := hmac.New(sha256.New, s.cfg.TokenSecret)
	mac.Write([]byte("handset-report:" + handsetUUID))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

// stationByPort finds the command station whose WiThrottle server listens on the
// port the handset is connected to. A station may be on several layouts; then the
// one where the handset is connected wins.
func (s *Remote) stationByPort(ctx context.Context, ref HandsetRef) (layoutID, csID uint, err error) {
	layouts, err := s.cfg.Layouts.ListSelectable(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, layout := range layouts {
		if layout.IsSystem {
			continue
		}
		stations, err := s.cfg.Layouts.ListCommandStations(ctx, layout.ID)
		if err != nil {
			return 0, 0, err
		}
		for _, cs := range stations {
			if !cs.WithrottleServerEnabled || cs.EffectiveWithrottleInboundPort() != ref.Port {
				continue
			}
			here, err := s.isPresent(ctx, layout.ID, cs.ID, ref.clientKey())
			if err != nil {
				return 0, 0, err
			}
			if here {
				return layout.ID, cs.ID, nil
			}
			if csID == 0 {
				layoutID, csID = layout.ID, cs.ID
			}
		}
	}
	if csID == 0 {
		return 0, 0, svcerrors.ErrHandsetStationNotFound
	}
	return layoutID, csID, nil
}

func (s *Remote) isPresent(ctx context.Context, layoutID, csID uint, clientKey string) (bool, error) {
	snap, _, err := s.cfg.Pairing.GetClientsSnapshot(ctx, layoutID, csID)
	if err != nil {
		return false, err
	}
	for _, c := range snap.Clients {
		if c.ClientKey == clientKey {
			return true, nil
		}
	}
	return false, nil
}
