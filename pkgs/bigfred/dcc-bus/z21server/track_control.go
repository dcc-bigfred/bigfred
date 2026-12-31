package z21server

import (
	"context"
	"net"

	"github.com/sirupsen/logrus"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotes"
)

func isSetStop(header uint16, pkt []byte) bool {
	return header == HeaderXBus && len(pkt) >= 5 && pkt[4] == 0x80
}

func isSetTrackPowerOff(header uint16, pkt []byte) bool {
	return header == HeaderXBus && len(pkt) >= 6 && pkt[4] == 0x21 && pkt[5] == 0x80
}

func isSetTrackPowerOn(header uint16, pkt []byte) bool {
	return header == HeaderXBus && len(pkt) >= 6 && pkt[4] == 0x21 && pkt[5] == 0x81
}

func buildBCStoppedReply() []byte {
	x := []byte{0x81, 0x00}
	x = append(x, xorSum(x))
	return buildXBusReply(x)
}

func buildBCTrackPowerReply(on bool) []byte {
	state := byte(0x00)
	if on {
		state = 0x01
	}
	x := []byte{0x61, state}
	x = append(x, xorSum(x))
	return buildXBusReply(x)
}

func (s *Server) broadcastTrackPower(on bool) {
	s.broadcastDriving(buildBCTrackPowerReply(on))
}

// OnRadioStop broadcasts LAN_X_BC_STOPPED and, right after it,
// LAN_X_BC_TRACK_POWER_ON. The first is the truth about a Radio Stop: the locos
// stopped, the track power stayed on. The second ends the stop for the handset, as
// BigFred takes drive commands again at once. Without it a handset would wait in
// its STOP state for a power-on that not every command station can confirm.
func (s *Server) OnRadioStop(context.Context) {
	s.broadcastDriving(buildBCStoppedReply(), buildBCTrackPowerReply(true))
}

// broadcastDriving sends pkts, in order, to every client that enabled the driving
// broadcasts.
func (s *Server) broadcastDriving(pkts ...[]byte) {
	if s.protoServer() == nil && s.conn == nil {
		return
	}
	for _, client := range s.registry.Snapshot() {
		if s.registry.BroadcastFlags(client.Key)&broadcastFlagDriving == 0 {
			continue
		}
		for _, pkt := range pkts {
			_ = s.writeUDP(&client.Addr, client.Key, pkt)
		}
	}
}

func (s *Server) handleSetStop(ctx context.Context, remote *net.UDPAddr, client *Client) {
	p, ok := s.registry.Paired(client.Key)
	if !ok || s.cfg.Drive == nil {
		return
	}
	addr := s.registry.CurrentLoco(client.Key)
	if addr == 0 {
		if s.log != nil {
			s.log.WithField("client", client.Key).Info("z21 estop ignored: no active loco")
		}
		_ = s.writeUDP(remote, client.Key, buildBCStoppedReply())
		return
	}
	scope := remotes.DriveScope{
		AllowedAddrs:     p.AllowedAddrs,
		AllowAllVehicles: p.AllowAllVehicles,
	}
	if !s.cfg.Drive.AuthorizeDrive(p.UserID, addr, scope) {
		if s.log != nil {
			s.log.WithFields(logrus.Fields{
				"client": client.Key,
				"loco":   addr,
			}).Info("z21 estop rejected: not authorized")
		}
		_ = s.writeUDP(remote, client.Key, buildBCStoppedReply())
		return
	}
	session := remotes.HandsetSession{ClientKey: client.Key, UserID: p.UserID}
	s.cfg.Drive.ApplyHandsetPilotEStop(ctx, session, addr)
	if s.log != nil {
		s.log.WithFields(logrus.Fields{
			"client": client.Key,
			"userId": p.UserID,
			"loco":   addr,
		}).Info("z21 handset estop")
	}
	_ = s.writeUDP(remote, client.Key, buildBCStoppedReply())
}

// handleTrackPowerOff turns "track power off" of a handset into a Radio Stop. The
// handsets hear about it from OnRadioStop, when the command comes back over the
// layout channel; a broadcast here would be a second one, and a wrong one, as the
// power stays on.
func (s *Server) handleTrackPowerOff(ctx context.Context, client *Client) {
	p, ok := s.registry.Paired(client.Key)
	if !ok || s.cfg.Drive == nil {
		return
	}
	if err := s.cfg.Drive.TriggerLayoutRadioStop(ctx, p.UserID, contract.RemoteProtocolZ21); err != nil && s.log != nil {
		s.log.WithError(err).WithField("client", client.Key).Warn("z21 radio stop publish failed")
		return
	}
	if s.log != nil {
		s.log.WithFields(logrus.Fields{
			"client": client.Key,
			"userId": p.UserID,
		}).Info("z21 handset radio stop")
	}
}

func (s *Server) handleTrackPowerOn(ctx context.Context, client *Client) {
	p, ok := s.registry.Paired(client.Key)
	if !ok || s.cfg.Drive == nil {
		return
	}
	// Station-local: any paired handset may restore power on this CS only.
	if err := s.cfg.Drive.TriggerStationTrackPowerOn(ctx, p.UserID, contract.RemoteProtocolZ21); err != nil {
		if s.log != nil {
			s.log.WithError(err).WithFields(logrus.Fields{
				"client": client.Key,
				"userId": p.UserID,
			}).Warn("z21 track power on failed")
		}
		return
	}
	if s.log != nil {
		s.log.WithFields(logrus.Fields{
			"client": client.Key,
			"userId": p.UserID,
		}).Info("z21 handset track power on")
	}
	s.broadcastTrackPower(true)
}
