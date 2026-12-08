package cmd

import (
	"context"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotes"
	"github.com/dcc-bigfred/proto/go/pkgs/commandstation"
)

// CollectHandsetDriveTargets returns locomotive addresses that should be
// emergency-stopped when a handset goes idle: what it subscribed to and the
// user's moving locos in its scope, except those another live session drives.
func (r *Router) CollectHandsetDriveTargets(
	ctx context.Context,
	session remotes.HandsetSession,
	subscribed []uint16,
	scope remotes.DriveScope,
) []uint16 {
	sessionID := remotes.HandsetSessionID(session.ClientKey)
	seen := make(map[uint16]struct{}, 8)
	var addrs []uint16
	add := func(addr uint16) {
		if _, ok := seen[addr]; ok {
			return
		}
		seen[addr] = struct{}{}
		if !r.drivenByOther(sessionID, addr) {
			addrs = append(addrs, addr)
		}
	}
	for _, addr := range subscribed {
		add(addr)
	}
	inScope := scope.AllowedAddrs
	if scope.AllowAllVehicles {
		inScope = r.roster.AllowedAddrs()
	}
	for _, addr := range inScope {
		if r.isHandsetControlledLoco(ctx, session.UserID, addr) {
			add(addr)
		}
	}
	return addrs
}

// drivenByOther reports whether a session other than sessionID drives addr and
// still holds it. An unknown driver, or one that is gone, counts as nobody, so
// the caller stops the loco.
func (r *Router) drivenByOther(sessionID string, addr uint16) bool {
	driver := r.store.DrivenBy(addr)
	return driver != "" && driver != sessionID && r.leaser != nil && r.leaser.Holds(driver, addr)
}

func (r *Router) isHandsetControlledLoco(_ context.Context, userID uint, addr uint16) bool {
	if r.store == nil {
		return true
	}
	snap := r.store.Snapshot(addr)
	if snap.Source == "" && snap.At == 0 && snap.Speed == 0 {
		return false
	}
	return snap.ControlledByUserID == userID && snap.Speed > 0
}

// ApplyHandsetIdleBrake emergency-stops moving locos under one handset.
func (r *Router) ApplyHandsetIdleBrake(ctx context.Context, session remotes.HandsetSession, subscribed []uint16, scope remotes.DriveScope) {
	addrs := r.CollectHandsetDriveTargets(ctx, session, subscribed, scope)
	if len(addrs) == 0 {
		return
	}
	r.applyEmergencyStop(ctx, session.UserID, remotes.HandsetSessionID(session.ClientKey), addrs, "handset_idle", true)
}

// ApplyHandsetPilotEStop emergency-stops one locomotive from a handset estop.
func (r *Router) ApplyHandsetPilotEStop(ctx context.Context, session remotes.HandsetSession, addr uint16) {
	if addr == 0 {
		return
	}
	r.applyEmergencyStop(ctx, session.UserID, remotes.HandsetSessionID(session.ClientKey), []uint16{addr}, "handset_estop", false)
}

// TriggerLayoutRadioStop publishes the layout-wide radio stop command.
func (r *Router) TriggerLayoutRadioStop(ctx context.Context, userID uint, source string) error {
	if r == nil || r.redis == nil {
		return nil
	}
	return r.redis.PublishLayoutRadioStop(ctx, contract.RadioStopCommandWire{
		TriggeredByUserID: userID,
		TriggeredByLogin:  source,
		At:                time.Now().UTC().UnixMilli(),
	})
}

// TriggerStationTrackPowerOn turns main-track power on for this daemon's
// command station when the hardware supports it (LocoNet GPON, Z21
// LAN_X_SET_TRACK_POWER_ON). It does not fan out to other stations on the
// same layout; radio stop remains the layout-wide path.
func (r *Router) TriggerStationTrackPowerOn(_ context.Context, userID uint, source string) error {
	if r == nil || r.station == nil {
		return commandstation.ErrTrackPowerUnsupported
	}
	ctrl, ok := r.station.(commandstation.TrackPowerController)
	if !ok {
		return commandstation.ErrTrackPowerUnsupported
	}
	if err := ctrl.SetTrackPower(true); err != nil {
		return err
	}
	if r.log != nil {
		r.log.WithFields(logrus.Fields{
			"userId": userID,
			"source": source,
		}).Info("dcc-bus track power on")
	}
	return nil
}

// AuthorizeHandsetDrive checks handset vehicle scope and roster drive policy.
func (r *Router) AuthorizeHandsetDrive(userID uint, addr uint16, scope remotes.DriveScope) bool {
	return r.authorizeHandsetDrive(userID, addr, scope.AllowedAddrs, scope.AllowAllVehicles)
}

func (r *Router) authorizeHandsetDrive(userID uint, addr uint16, allowedAddrs []uint16, allowAll bool) bool {
	vehicle, onLayout := r.roster.AllowedVehicle(addr)
	if !onLayout {
		return false
	}
	if allowAll {
		return r.drive.CanDrive(userID, vehicle, true).Allowed
	}
	for _, a := range allowedAddrs {
		if a == addr {
			return r.drive.CanDrive(userID, vehicle, true).Allowed
		}
	}
	return false
}
