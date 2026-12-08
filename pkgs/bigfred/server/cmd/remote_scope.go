package cmd

import (
	"context"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/domain"
	svcerrors "github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/errors"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/security"
)

// RemoteVehicleRef is one vehicle a handset is paired for.
type RemoteVehicleRef struct {
	VehicleID string `json:"vehicleId"`
	Addr      uint16 `json:"addr"`
}

// resolveScope checks that the user may drive every chosen vehicle and returns
// their ids and DCC addresses. Both are empty when all vehicles are allowed.
func (s *Remote) resolveScope(ctx context.Context, layoutID, userID uint, chosen []string, allowAll bool) ([]string, []uint16, error) {
	if allowAll {
		if len(chosen) > 0 {
			return nil, nil, svcerrors.ErrZ21PairingScopeInvalid
		}
		return nil, nil, nil
	}
	if len(chosen) == 0 {
		return nil, nil, svcerrors.ErrZ21PairingScopeInvalid
	}
	rows, err := s.cfg.Roster.ListVehicles(ctx, layoutID)
	if err != nil {
		return nil, nil, err
	}
	trains, err := s.cfg.Roster.ListTrains(ctx, layoutID)
	if err != nil {
		return nil, nil, err
	}
	lessees, err := s.cfg.Snapshot.LesseesByVehicle(ctx, rows, trains)
	if err != nil {
		return nil, nil, err
	}
	byID := rosterByID(rows)
	vehicleIDs := make([]string, 0, len(chosen))
	addrs := make([]uint16, 0, len(chosen))
	seenAddr := make(map[uint16]struct{}, len(chosen))
	for _, id := range chosen {
		entry, ok := byID[id]
		if !ok {
			return nil, nil, svcerrors.ErrZ21VehicleNotOnRoster
		}
		driveSec := security.DriveSecurityContext{}
		if !driveSec.CanDrive(domain.User{ID: userID}, entry.Vehicle.OwnerUserID, domain.VehicleLesseeUserIDs(lessees[entry.Vehicle.ID])).Allowed {
			return nil, nil, svcerrors.ErrZ21VehicleNotDrivable
		}
		if entry.Vehicle.DCCAddress == nil {
			return nil, nil, svcerrors.ErrZ21VehicleNoDCCAddress
		}
		addr := *entry.Vehicle.DCCAddress
		vehicleIDs = append(vehicleIDs, id)
		if _, dup := seenAddr[addr]; !dup {
			seenAddr[addr] = struct{}{}
			addrs = append(addrs, addr)
		}
	}
	return vehicleIDs, addrs, nil
}

func rosterByID(rows []RosterVehicleEntry) map[string]RosterVehicleEntry {
	byID := make(map[string]RosterVehicleEntry, len(rows))
	for _, e := range rows {
		byID[string(e.Vehicle.ID)] = e
	}
	return byID
}

// vehicleRefs resolves stored vehicle ids; those that left the roster are dropped.
func vehicleRefs(byID map[string]RosterVehicleEntry, vehicleIDs []string) []RemoteVehicleRef {
	out := make([]RemoteVehicleRef, 0, len(vehicleIDs))
	for _, id := range vehicleIDs {
		if e, ok := byID[id]; ok && e.Vehicle.DCCAddress != nil {
			out = append(out, RemoteVehicleRef{VehicleID: id, Addr: *e.Vehicle.DCCAddress})
		}
	}
	return out
}
