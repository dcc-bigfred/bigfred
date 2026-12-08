# Handsets

How BigFred pairs, tracks and shows handsets (LongFred, WiThrottle apps, Z21 LAN).

## Who drives a loco, and when it stops

A user can drive from several handsets and the browser at once, so stopping is
decided per session, not per user.

- **Driver.** The session that sent the last speed command. Functions, watching a
  loco or opening its info do not make a session the driver. A throttle outside
  BigFred that moves the loco clears the driver.
- The driver is kept in the memory of `dcc-bus`. After a restart nobody is known
  to drive, and an unknown driver always means "stop".

| Event | What stops |
|---|---|
| A handset goes silent (idle brake, lost heartbeat) | What it subscribed to and the user's moving locos in its scope, **except** locos another live session drives. With the dead-man action of the vehicle |
| A handset disconnects, signs off, is unpaired or selects another loco; a tab closes | Every loco it was the last to hold, and every loco it drove that others still hold. DCC emergency stop, no horn |
| The user's last browser tab closes | The user's locos, except those a live handset drives. With the dead-man action |
| Radio stop | Everything |

"Live" means the driving session still holds its lease on the loco.

Two per-user rules stay as they were:

- **Single-vehicle control**, when enabled on the command station, still brakes the
  user's other vehicles, also those driven from another handset. The brake does not
  make the braking handset the driver of the other loco.
- **The vehicle cap** (default 8) is shared by all sessions of a user. It applies
  when a session takes a new loco, not to further commands on one it holds.

Code: `dcc-bus/state/loco_store.go` (`Drive`, `DrivenBy`), `dcc-bus/cmd/handset_drive.go`
(`drivenByOther`), `dcc-bus/slotlease/leaser.go` (`stopIfDriver`). Tests:
`dcc-bus/cmd/driver_test.go`.
