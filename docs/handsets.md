# Handsets

How BigFred pairs, tracks and shows handsets (LongFred, WiThrottle apps, Z21 LAN).

## What changed (December 2026)

A user could have one paired handset per command station. A second LongFred with the
same login was refused, and a Z21 app that changed its UDP port had to wait a minute.

| Now | Section |
|---|---|
| Any number of handsets per user; each is listed and unpaired on its own | [Pairing](#pairing) |
| A LongFred has a permanent UUID and pairs with one HTTP request | [Handset API](#handset-api) |
| A LongFred reports battery, signal and network once a minute | [Report](#report) |
| Admins see every handset of the layout with owner, signal, battery and ping, and can disconnect it | [Lists in the web UI](#lists-in-the-web-ui) |
| Both lists change live over the websocket | [Lists in the web UI](#lists-in-the-web-ui) |
| A handset that goes silent stops only its own trains | [Who drives a loco](#who-drives-a-loco-and-when-it-stops) |

**Versions.** Update in this order:

| # | Repository | Branch or tag | What |
|---|---|---|---|
| 1 | `proto` | `go/v0.1.4` (released) | Peer address of a WiThrottle session |
| 2 | `bigfred` | `feat/multiple-handsets` | Everything on this page. Also raises SQLite to 1.59 through `proto` |
| 2 | `bigfred-wizard` | `feat/multiple-handsets` | Adds a handset or pairs one again. Needs the new `remotes/status`, so update it together with BigFred |
| 3 | `longfred-software` | `feat/handset-uuid-report` | UUID, registration, reports |
| 3 | `longfred-service-app` | `feat/handset-uuid` | Reads the UUID over USB. Update it together with the firmware |
| – | `programming-center` | `chore/proto-v0.1.4` | CI uses the same `proto`; no change in behaviour |
| – | `docs` | `docs/multiple-handsets` | User and admin guides |

- New firmware needs a new BigFred; with an older one the handset says "Update
  BigFred". The endpoints that only the old firmware used
  (`/api/v1/remotes/handset-pairing`, `handset-session`) are gone.
- A LongFred paired before the update pairs again under its UUID. Its saved Wi-Fi and
  login stay. The old session expires by itself.
- Nothing changes for Z21 handsets and other WiThrottle clients; they do not need this
  API.

## Pairing

A user can have any number of handsets on a command station. Pairing one never
touches another.

| Handset | Pairs by | Client key | Session ends |
|---|---|---|---|
| LongFred | `register` or `pair-with-code`, see [Handset API](#handset-api) | `withrottle:<uuid>` | Unpair, `Q`, or 72 h without activity |
| Other WiThrottle clients (Engine Driver, WiFred) | Code typed with the function keys, or as the device name | `withrottle:<device id>` | The same |
| Z21 LAN (WLANmaus, Z21 app) | CV3 and CV4, by programming or function keys | `z21:<ip>:<port>` | Unpair, `LAN_LOGOFF`, or 60 s without a packet |
| Z21 LAN with IP stickiness | The same | `z21:<ip>` | Unpair, `LAN_LOGOFF`, or 72 h |

- **A LongFred has its own UUID**, made on its first start. It is the WiThrottle
  device id (`HU<uuid>`) and names the handset in the API, so it survives pairing
  again and changing the account.
- The web UI keeps one pending code per user and command station, valid for 5
  minutes. A handset that registers itself does not use or cancel it.
- **Unpairing is not a block.** A LongFred with a saved login pairs again when it
  reconnects or its operator drives. Its locos then start from speed 0. Deactivating the account keeps it out.
- A handset that is already paired does not take a code typed with the function
  keys; unpair it first. A LongFred that pairs again replaces its own session, also
  one of another user.
- The server answers heartbeats (`*`), at most every half period. A LongFred that hears
  nothing for two periods takes the connection for dead; with a train at steady speed
  that used to happen every 20 s.
- Z21 sessions live in Redis longer than their 60 s, so that a handset survives a
  restart of `dcc-bus`. A minute after the start `dcc-bus` drops those that have not
  spoken since.

### Redis

| Key | Content | Written by |
|---|---|---|
| `bigfred:remote:active:<layout>:<cs>:<clientKey>` | The session: user, vehicle scope, times, name and IP of the last connection | loco-server, dcc-bus |
| `bigfred:remote:req…`, `reqbyuser`, `reqdedup` | Pending codes | loco-server |
| `bigfred:remote:clients:<layout>:<cs>` | Who is connected | dcc-bus |
| `bigfred:remote:report:<uuid>` | Last report of a handset, 72 h | loco-server |
| `bigfred:remote:ping:<ip>` | Last ICMP result, three probe intervals | remote-icmp |

The sessions are the only register of paired handsets: a list is a `SCAN` over their
prefix. There is no SQL table, as a handset leaves the list with its session.

## Handset API

For the handsets themselves, plain HTTP on the port of the web UI. Every request
carries `uuid` and `port`, the WiThrottle port the handset is connected to. The port
is unique per command station, so it tells which station is meant.

### Pairing

```
POST /handsets-api/v1/remotes/register
{"uuid":"3f2b8c1e-5d4a-4f6b-9c7d-0a1b2c3d4e5f","port":12090,"login":"alice","pin":"1234"}

POST /handsets-api/v1/remotes/pair-with-code
{"uuid":"3f2b8c1e-5d4a-4f6b-9c7d-0a1b2c3d4e5f","port":12090,"pairingCode":"120945"}
```

| | `register` | `pair-with-code` |
|---|---|---|
| For | A handset with a saved account | A handset without one; the user makes the code in the web UI |
| Vehicles | All the user may drive | Those chosen with the code |
| 200, nothing changed | The session is this user's | The code is the one that paired this handset |

Both answer `{"token":"<32 hex digits>"}` with **201** when they made a session and
**200** when it was there. They can be repeated at will; a repeat also repairs a
message that `dcc-bus` missed. After a 201 the connected handset gets its roster and
`HmPaired as <user id>` on the WiThrottle connection, and can drive from then on.

| Status | `error` | Meaning |
|---|---|---|
| 400 | `invalid_body`, `invalid_request` | Not JSON, over 4096 bytes, no canonical UUID, no port |
| 401 | `invalid_credentials`, `invalid_pairing_code` | Do not repeat without new input |
| 403 | `account_deactivated` | |
| 404 | `station_not_found` | No enabled WiThrottle server on that port |
| 422 | `layout_locked` | |
| 429 | `rate_limited` | Over 30 failures a minute from the address, for the login or for the UUID; or over 300 wrong codes a minute in total |
| 503 | `remote_not_configured` | Redis is not running |

Only failures count towards the limits, and the address is that of the connection,
not of a forwarding header.

### Report

```
POST /handsets-api/v1/remotes/report
Authorization: Bearer <token>

{"uuid":"…","port":12090,"hostname":"longred_ab12cd","name":"Yard","variant":"…","firmware":"0.1.0",
 "battery":{"percent":87,"millivolts":4010,"usbPower":true,"charge":"fast"},
 "network":{"ssid":"hall","bssid":"…","channel":6,"rssi":-61,"mac":"…","ip":"10.0.0.5","prefix":24,
            "gateway":"10.0.0.1","dns":"10.0.0.1","dhcp":true,
            "roaming":{"r":"on","k":"off","v":"unsupported"}}}
```

- **204**; **401** `invalid_token`; **404** `remote_session_not_found` when the
  handset is not paired.
- Everything but `uuid` and `port` is optional. Fields that are not listed here are
  dropped, so a Wi-Fi password cannot be stored.
- `charge`: `idle`, `pre`, `fast`, `done`. `roaming`: `unsupported` (the handset
  cannot), `off` (the AP does not offer it), `on`.
- The token is an HMAC of the UUID with the server secret. It does not change between
  calls and allows nothing but reports for that handset.

What a LongFred sends:

| | ESP32-C6 (v1a, MarkWTech) | v1b, RTL8811AU / RTL8852BU | v1b, AIC8800 |
|---|---|---|---|
| Battery | If the board measures it | Yes | Yes |
| `charge` | Boards with the SGM41511 charger | Yes | Yes |
| `rssi` | Live | Live | Left out: the driver knows only the value from the scan |
| `roaming` | `unsupported` | `on` or `off`, from the current AP | `unsupported` |

The first report follows a new pairing at once. The period is
`HANDSET_REPORT_PERIOD_S` in the firmware (`crates/app/src/config/network.rs`), set at
build time. After a 401 or 404 the handset stops reporting until it registers again, so
a report never brings back a handset that was unpaired.

Code: `server/http/handset_api.go`, `server/cmd/remote_api.go`,
`contract/handset.go`.

## Lists in the web UI

Paths below `/api/v1/layouts/{id}`:

| Endpoint | Who | What |
|---|---|---|
| `GET …/command-stations/{cs}/remotes/status` | User | Own handsets, pending code, enabled protocols |
| `POST …/command-stations/{cs}/remotes/{protocol}/pairing` | User | New code |
| `DELETE …/command-stations/{cs}/remotes/pairing` | User | Cancel the code |
| `PATCH`, `DELETE …/command-stations/{cs}/remotes/session?clientKey=` | User | Vehicles of, or unpair, an own handset |
| `GET …/remotes/handsets` | Admin | Every handset of the layout with its owner, also connected ones nobody paired |
| `DELETE …/command-stations/{cs}/remotes/handsets?clientKey=` | Admin | Unpair any handset; recorded as `audit_handset_unpaired` |

REST gives a page its first state, then the control websocket (`/api/v1/ws`) keeps it
current:

| Event | To | Payload |
|---|---|---|
| `remote.myHandsetsChanged` | Each user of the layout | `commandStationId`, own `handsets`, `pendingPairing` |
| `remote.handsetsChanged` | Admins of the layout | `commandStationId`, all `handsets` of that station |

An event always carries the whole list of one station. What causes one:

| Change | Reaches loco-server by |
|---|---|
| Connection, pairing, unpairing, idle brake in `dcc-bus` | `remote.clients.changed` on `dcc-bus:evt:<layout>:<cs>` |
| ICMP result | `remote.handset.changed` on the same channel, from `remote-icmp` |
| Report, registration, scope, unpairing over HTTP | Direct call |
| Expired session, dead `dcc-bus` | A sweep every 15 s |

`server/service/handset_feed.go` joins bursts (one rebuild per station in 500 ms),
does nothing while nobody is logged in to the layout, and skips a list in which only
times moved.

| Column | Source | Empty when |
|---|---|---|
| Online | Connected, and heard within 90 s | |
| Signal, battery | Report | The handset does not report (all but LongFred) |
| Ping | `remote-icmp`, every 30 s | It is not running (it is part of BigFred OS), or the device has never answered; many phones do not |
| IP | Connection, else the last one | |
| Name | Report, else the WiThrottle device name | Z21 |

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
| Radio stop | Everything. Every handset is told, see [Radio stop](#radio-stop) |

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

## Radio stop

After a radio stop from the web UI or from a handset, `dcc-bus` first stops the locos
and then tells every connected handset, paired or not, so that it can sound an alarm:

| Protocol | Messages, one right after the other |
|---|---|
| WiThrottle | `PPA0`, `PPA1` |
| Z21 (clients with the driving broadcasts on, flag `0x00000001`) | `LAN_X_BC_STOPPED`, `LAN_X_BC_TRACK_POWER_ON` |

- **A radio stop does not cut the track power**, and anybody may drive again at once.
  WiThrottle has no message for "all locos stopped"; `PPA0` ("track power off") is the
  nearest. The second message ends the stop, so that no app keeps showing "power off"
  and the next radio stop is a new alarm.
- The greeting of a new connection always says "power on" (`PPA1`).
- "Track power off" of a paired Z21 handset is a radio stop. A WiThrottle handset cannot
  trigger one: BigFred ignores its `PPA` commands.
- A handset with a stuck connection delays neither the stop nor the other handsets.

Code: `dcc-bus/cmd/radio_stop.go`, `OnRadioStop` in `dcc-bus/withrottle/server.go` and
`dcc-bus/z21server/track_control.go`.

## Limits

- Unpairing does not block a handset; see [Pairing](#pairing).
- A Z21 handset has no permanent identity. With a new port (or a new address, with IP
  stickiness) it is a new handset and needs a new code.
- The vehicle cap and single-vehicle control are per user, not per handset.
- The direction command of a WiThrottle handset that has not set a speed yet is sent
  with speed 0. Selecting a loco on a LongFred therefore stops it when somebody else is
  driving it.
- The handset API is plain HTTP, like the web UI on the local network. Login and PIN
  cross the network unencrypted.

## Verification

Done on a computer:

- Go tests for pairing, the API and its limits, stop rules, Z21 compatibility, the
  websocket feed and access rights; unit tests of the web UI, the wizard, the firmware
  and the service app.
- BigFred, a simulated command station and two LongFred emulators with one login: both
  register and report, one dies while the other drives on, the next report comes after
  60 s, an admin disconnects one, its operator drives and it pairs again from speed 0.
- A LongFred emulator pairing with a code, and one with a wrong PIN (one request, one
  message).
- Both web pages in a browser, live, also at phone width.

Not done, needs hardware:

- Two LongFreds on one account, one of them leaving Wi-Fi range.
- A WLANmaus or the Z21 app next to a LongFred.
- Battery, signal, roaming and ping values of real boards.
