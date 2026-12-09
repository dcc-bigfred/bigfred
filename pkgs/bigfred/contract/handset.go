package contract

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
)

// What a handset reports about itself and what BigFred measures about it.

const (
	// RemoteHandsetChangedEvent tells loco-server that something it shows about
	// the handsets of a command station changed outside dcc-bus (ICMP results).
	RemoteHandsetChangedEvent = "remote.handset.changed"

	HandsetReportKeyTmpl = "bigfred:remote:report:%s"
	HandsetPingKeyTmpl   = "bigfred:remote:ping:%s"

	// maxHandsetText bounds every string of a report.
	maxHandsetText = 64
)

// HandsetReportKey is the Redis STRING key of a handset's last report.
func HandsetReportKey(handsetUUID string) string {
	return fmt.Sprintf(HandsetReportKeyTmpl, handsetUUID)
}

// HandsetPingKey is the Redis STRING key of the last ICMP result for an IP.
func HandsetPingKey(ip string) string {
	return fmt.Sprintf(HandsetPingKeyTmpl, ip)
}

// ValidHandsetUUID accepts the canonical lower-case form only, so that one
// handset has one client key.
func ValidHandsetUUID(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id != uuid.Nil && id.String() == s
}

// HandsetReport is the status a handset posts, as it is stored and shown. It
// lists every accepted field: there is none for the Wi-Fi password.
type HandsetReport struct {
	Hostname string          `json:"hostname,omitempty"`
	Name     string          `json:"name,omitempty"`
	Variant  string          `json:"variant,omitempty"`
	Firmware string          `json:"firmware,omitempty"`
	Battery  *HandsetBattery `json:"battery,omitempty"`
	Network  *HandsetNetwork `json:"network,omitempty"`
}

// HandsetBattery is absent on a handset that cannot measure its battery.
type HandsetBattery struct {
	Percent    uint8  `json:"percent"`
	Millivolts uint16 `json:"millivolts,omitempty"`
	// USBPower is true while external power is connected.
	USBPower bool `json:"usbPower"`
	// Charge is the charger state, "" when the board has no charger chip.
	Charge string `json:"charge,omitempty"`
}

// HandsetNetwork describes the Wi-Fi link and the IP settings in use.
type HandsetNetwork struct {
	SSID    string `json:"ssid,omitempty"`
	BSSID   string `json:"bssid,omitempty"`
	Channel uint8  `json:"channel,omitempty"`
	// RSSI in dBm; absent when the driver has no live value.
	RSSI    *int8           `json:"rssi,omitempty"`
	MAC     string          `json:"mac,omitempty"`
	IP      string          `json:"ip,omitempty"`
	Prefix  uint8           `json:"prefix,omitempty"`
	Gateway string          `json:"gateway,omitempty"`
	DNS     string          `json:"dns,omitempty"`
	DHCP    bool            `json:"dhcp"`
	Roaming *HandsetRoaming `json:"roaming,omitempty"`
}

// HandsetRoaming holds the state of 802.11r, k and v on the current link:
// "unsupported" (the handset cannot), "off" (the AP does not offer it) or "on".
type HandsetRoaming struct {
	R string `json:"r"`
	K string `json:"k"`
	V string `json:"v"`
}

var (
	errHandsetReport = errors.New("handset report: value out of range")

	handsetChargeStates = []string{"", "idle", "pre", "fast", "done"}
	handsetRoamStates   = []string{"unsupported", "off", "on"}
)

// Validate rejects values the UI could not show sensibly.
func (r HandsetReport) Validate() error {
	texts := []string{r.Hostname, r.Name, r.Variant, r.Firmware}
	if b := r.Battery; b != nil {
		if b.Percent > 100 || !slices.Contains(handsetChargeStates, b.Charge) {
			return errHandsetReport
		}
	}
	if n := r.Network; n != nil {
		texts = append(texts, n.SSID, n.BSSID, n.MAC, n.IP, n.Gateway, n.DNS)
		if n.Prefix > 32 {
			return errHandsetReport
		}
		if ro := n.Roaming; ro != nil {
			for _, state := range []string{ro.R, ro.K, ro.V} {
				if !slices.Contains(handsetRoamStates, state) {
					return errHandsetReport
				}
			}
		}
	}
	for _, text := range texts {
		if len(text) > maxHandsetText {
			return errHandsetReport
		}
	}
	return nil
}

// HandsetReportWire is stored at HandsetReportKey.
type HandsetReportWire struct {
	HandsetReport
	ReportedAt int64 `json:"reportedAt"` // unix ms UTC
}

// HandsetReportTTL keeps a report as long as an idle session may live.
const HandsetReportTTL = RemoteStickySessionIdle

// HandsetPingWire is stored at HandsetPingKey.
type HandsetPingWire struct {
	// RTTMicros is 0 when the last probe got no answer.
	RTTMicros int64 `json:"rttUs,omitempty"`
	At        int64 `json:"at"` // unix ms UTC
	// LastReplyAt is 0 for a device that never answered; many phones do not.
	LastReplyAt int64 `json:"lastReplyAt,omitempty"`
}

// HandsetPingTTL outlives a few missed probes of the given interval.
func HandsetPingTTL(interval time.Duration) time.Duration { return 3 * interval }
