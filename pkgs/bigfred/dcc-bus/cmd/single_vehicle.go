package cmd

import (
	"context"
	stderrors "errors"

	"github.com/dcc-bigfred/proto/go/pkgs/commandstation"
)

// enforceSingleVehicleControl stops the user's other moving vehicles (speed > 1)
// when single-vehicle control is enabled. activeAddrs are the addresses of the
// vehicle or consist the user is taking control of; they are not braked.
func (r *Router) enforceSingleVehicleControl(ctx context.Context, actor Actor, activeAddrs ...uint16) {
	if r == nil || !r.singleVehicleControl {
		return
	}
	skip := make(map[uint16]struct{}, len(activeAddrs))
	for _, addr := range activeAddrs {
		skip[addr] = struct{}{}
	}
	for _, addr := range r.roster.AllowedAddrs() {
		if _, ok := skip[addr]; ok {
			continue
		}
		snap := r.store.Snapshot(addr)
		if snap.ControlledByUserID != actor.UserID || snap.Speed <= 1 {
			continue
		}
		if err := r.brakeForPolicy(ctx, addr, snap.Forward, "single_vehicle_control"); err != nil {
			r.log.WithError(err).WithField("addr", addr).Warn("dcc-bus single vehicle control brake failed")
		}
	}
}

// brakeForPolicy stops addr without taking it over: whoever drives it stays its
// driver and no lease is added, as with a handset of the same user.
func (r *Router) brakeForPolicy(ctx context.Context, addr uint16, forward bool, source string) error {
	if err := r.dcc.SetSpeed(addr, 0, forward, false); err != nil && !stderrors.Is(err, commandstation.ErrSpeedSuperseded) {
		return err
	}
	r.broadcastLocoState(ctx, r.store.SetSpeedPreservingUser(addr, 0, forward, source), "")
	return nil
}
