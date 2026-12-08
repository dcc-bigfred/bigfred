package protocol

import (
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/remotepairing"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/cmd"
)

// RemoteStatus is returned by GET …/remotes/status.
type RemoteStatus struct {
	AvailableProtocols []cmd.RemoteProtocolInfo `json:"availableProtocols"`
	MyHandsets
}

// MyHandsets is the live part of RemoteStatus.
type MyHandsets struct {
	PendingPairing *RemotePendingPairing `json:"pendingPairing"`
	Handsets       []cmd.Handset         `json:"handsets"`
}

// MyHandsetsChanged is the remote.myHandsetsChanged event.
type MyHandsetsChanged struct {
	CommandStationID uint `json:"commandStationId"`
	MyHandsets
}

// RemoteHandsets is returned by GET /layouts/{id}/remotes/handsets.
type RemoteHandsets struct {
	Handsets []cmd.Handset `json:"handsets"`
}

// RemoteHandsetsChanged is the remote.handsetsChanged event: all handsets of one
// command station.
type RemoteHandsetsChanged struct {
	CommandStationID uint          `json:"commandStationId"`
	Handsets         []cmd.Handset `json:"handsets"`
}

// RemotePendingPairing is an in-flight pairing code.
type RemotePendingPairing struct {
	Protocol         string `json:"protocol"`
	PairingCV3       int    `json:"pairingCV3,omitempty"`
	PairingCV4       int    `json:"pairingCV4,omitempty"`
	PairingCode      string `json:"pairingCode,omitempty"`
	DisplayLabel     string `json:"displayLabel"`
	CreatedAt        int64  `json:"createdAt"`
	ExpiresAt        int64  `json:"expiresAt"`
	HandsetBrakeSecs uint   `json:"handsetBrakeSecs,omitempty"`
}

// ToRemoteStatus maps the status of one user on one command station.
func ToRemoteStatus(in cmd.RemoteStatus) RemoteStatus {
	return RemoteStatus{AvailableProtocols: in.AvailableProtocols, MyHandsets: ToMyHandsets(in.MyHandsets)}
}

// ToMyHandsets maps the live part of the status.
func ToMyHandsets(in cmd.MyHandsets) MyHandsets {
	out := MyHandsets{Handsets: in.Handsets}
	if p := in.Pending; p != nil {
		out.PendingPairing = &RemotePendingPairing{
			Protocol:         p.Protocol,
			PairingCV3:       p.PairingCV3,
			PairingCV4:       p.PairingCV4,
			PairingCode:      p.PairingCode,
			DisplayLabel:     p.DisplayLabel,
			CreatedAt:        p.CreatedAt,
			ExpiresAt:        remotepairing.PendingExpiresAt(*p).UnixMilli(),
			HandsetBrakeSecs: contract.NormaliseHandsetBrakeSecs(p.HandsetBrakeSecs),
		}
	}
	return out
}

// RemotePairingResponse is returned by POST …/remotes/{protocol}/pairing.
type RemotePairingResponse struct {
	Protocol         string `json:"protocol"`
	PairingCV3       int    `json:"pairingCV3,omitempty"`
	PairingCV4       int    `json:"pairingCV4,omitempty"`
	PairingCode      string `json:"pairingCode,omitempty"`
	DisplayLabel     string `json:"displayLabel"`
	CreatedAt        int64  `json:"createdAt"`
	ExpiresAt        int64  `json:"expiresAt"`
	HandsetBrakeSecs uint   `json:"handsetBrakeSecs"`
	Instructions     string `json:"instructions"`
}

// ToRemotePairingResponse maps a pending wire to the pairing response.
func ToRemotePairingResponse(req contract.RemotePendingWire) RemotePairingResponse {
	out := RemotePairingResponse{
		Protocol:         req.Protocol,
		DisplayLabel:     req.DisplayLabel,
		CreatedAt:        req.CreatedAt,
		ExpiresAt:        remotepairing.PendingExpiresAt(req).UnixMilli(),
		HandsetBrakeSecs: contract.NormaliseHandsetBrakeSecs(req.HandsetBrakeSecs),
	}
	if req.Protocol == contract.RemoteProtocolZ21 {
		out.PairingCV3 = req.PairingCV3
		out.PairingCV4 = req.PairingCV4
		out.Instructions = "Enter the code via function keys on the numeric keypad, or set CV3 and CV4 in programming mode on any locomotive."
	}
	if req.Protocol == contract.RemoteProtocolWithrottle {
		out.PairingCode = req.PairingCode
		out.Instructions = "Select the “Pair with BigFred” locomotive (address 3) from the loco list and press function keys F0–F9 for each digit, or set your device name to the six-digit code without spaces."
	}
	return out
}
