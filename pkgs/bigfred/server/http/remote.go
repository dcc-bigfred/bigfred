package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/cmd"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/domain"
	svcerrors "github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/errors"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/protocol"
)

// RemoteHandler exposes protocol-agnostic handset pairing REST endpoints.
type RemoteHandler struct {
	svc   *cmd.Remote
	auth  *cmd.Auth
	audit cmd.AuditPublisher
}

// NewRemoteHandler returns a RemoteHandler. auth gates the admin-only endpoints
// against the caller's effective role.
func NewRemoteHandler(svc *cmd.Remote, auth *cmd.Auth, audit cmd.AuditPublisher) *RemoteHandler {
	return &RemoteHandler{svc: svc, auth: auth, audit: audit}
}

func (h *RemoteHandler) requireRemote(w http.ResponseWriter, r *http.Request) (uint, cmd.Identity, bool) {
	layoutID, actor, ok := requireOwnLayout(w, r)
	if !ok {
		return 0, actor, false
	}
	if h.svc == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "remote_not_configured")
		return 0, actor, false
	}
	return layoutID, actor, true
}

// requireAdminRemote is requireRemote plus an effective-admin check, used
// for endpoints that surface every connected handset (IPs, user logins).
func (h *RemoteHandler) requireAdminRemote(w http.ResponseWriter, r *http.Request) (uint, cmd.Identity, bool) {
	layoutID, actor, ok := h.requireRemote(w, r)
	if !ok {
		return 0, actor, false
	}
	if h.auth == nil {
		// No auth wired (tests) — fall back to permanent role.
		if !actor.HasRole(domain.RoleAdmin) {
			writeJSONError(w, http.StatusForbidden, "forbidden")
			return 0, actor, false
		}
		return layoutID, actor, true
	}
	eff, err := h.auth.Effective(r.Context(), actor.User, actor.Layout.ID)
	if err != nil || !eff.Has(domain.RoleAdmin) {
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return 0, actor, false
	}
	return layoutID, actor, true
}

// GetStatus handles GET …/remotes/status.
func (h *RemoteHandler) GetStatus(w http.ResponseWriter, r *http.Request) {
	layoutID, actor, ok := h.requireRemote(w, r)
	if !ok {
		return
	}
	csID, ok := parseUintParam(r, "csid")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid_id")
		return
	}
	status, err := h.svc.GetStatus(r.Context(), layoutID, csID, actor.User.ID)
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(protocol.ToRemoteStatus(status))
}

// ListHandsets handles GET /layouts/{id}/remotes/handsets. Admin-only: every
// handset of the layout with its owner and address.
func (h *RemoteHandler) ListHandsets(w http.ResponseWriter, r *http.Request) {
	layoutID, _, ok := h.requireAdminRemote(w, r)
	if !ok {
		return
	}
	handsets, err := h.svc.ListLayoutHandsets(r.Context(), layoutID)
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(protocol.RemoteHandsets{Handsets: handsets})
}

// UnpairAny handles DELETE …/remotes/handsets?clientKey=. Admin-only.
func (h *RemoteHandler) UnpairAny(w http.ResponseWriter, r *http.Request) {
	layoutID, actor, ok := h.requireAdminRemote(w, r)
	if !ok {
		return
	}
	csID, ok := parseUintParam(r, "csid")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid_id")
		return
	}
	removed, err := h.svc.UnpairAny(r.Context(), layoutID, csID, r.URL.Query().Get("clientKey"))
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	if h.audit != nil {
		_ = h.audit.Publish(r.Context(), layoutID, cmd.AuditActor{UserID: actor.User.ID, Login: actor.User.Login},
			"audit_handset_unpaired", map[string]string{"handset": removed.ClientKey, "name": removed.Name, "owner": removed.UserLogin})
	}
	w.WriteHeader(http.StatusNoContent)
}

type remotePairingRequest struct {
	VehicleIDs       []string `json:"vehicleIds"`
	AllowAllVehicles bool     `json:"allowAllVehicles"`
	HandsetBrakeSecs uint     `json:"handsetBrakeSecs"`
}

// StartPairing handles POST …/remotes/{protocol}/pairing.
func (h *RemoteHandler) StartPairing(w http.ResponseWriter, r *http.Request) {
	layoutID, actor, ok := h.requireRemote(w, r)
	if !ok {
		return
	}
	csID, ok := parseUintParam(r, "csid")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid_id")
		return
	}
	protocolName := chi.URLParam(r, "protocol")
	if protocolName == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_protocol")
		return
	}
	var req remotePairingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_body")
		return
	}
	pending, err := h.svc.StartPairing(r.Context(), layoutID, csID, actor.User.ID, protocolName, cmd.RemoteStartPairingInput{
		UserLogin:        actor.User.Login,
		VehicleIDs:       req.VehicleIDs,
		AllowAllVehicles: req.AllowAllVehicles,
		HandsetBrakeSecs: req.HandsetBrakeSecs,
	})
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(protocol.ToRemotePairingResponse(pending))
}

// CancelPairing handles DELETE …/remotes/pairing.
func (h *RemoteHandler) CancelPairing(w http.ResponseWriter, r *http.Request) {
	layoutID, actor, ok := h.requireRemote(w, r)
	if !ok {
		return
	}
	csID, ok := parseUintParam(r, "csid")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid_id")
		return
	}
	if err := h.svc.CancelPairing(r.Context(), layoutID, csID, actor.User.ID); err != nil {
		writeRemoteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type remoteSessionRequest struct {
	VehicleIDs       []string `json:"vehicleIds"`
	AllowAllVehicles *bool    `json:"allowAllVehicles"`
}

// UpdateSession handles PATCH …/remotes/session.
func (h *RemoteHandler) UpdateSession(w http.ResponseWriter, r *http.Request) {
	layoutID, actor, ok := h.requireRemote(w, r)
	if !ok {
		return
	}
	csID, ok := parseUintParam(r, "csid")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid_id")
		return
	}
	var req remoteSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_body")
		return
	}
	if err := h.svc.UpdateSession(r.Context(), layoutID, csID, actor.User.ID, cmd.RemoteUpdateSessionInput{
		VehicleIDs:       req.VehicleIDs,
		AllowAllVehicles: req.AllowAllVehicles,
		ClientKey:        r.URL.Query().Get("clientKey"),
	}); err != nil {
		writeRemoteError(w, err)
		return
	}
	status, err := h.svc.GetStatus(r.Context(), layoutID, csID, actor.User.ID)
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(protocol.ToRemoteStatus(status))
}

// Unpair handles DELETE …/remotes/session.
func (h *RemoteHandler) Unpair(w http.ResponseWriter, r *http.Request) {
	layoutID, actor, ok := h.requireRemote(w, r)
	if !ok {
		return
	}
	csID, ok := parseUintParam(r, "csid")
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "invalid_id")
		return
	}
	if err := h.svc.Unpair(r.Context(), layoutID, csID, actor.User.ID, r.URL.Query().Get("clientKey")); err != nil {
		writeRemoteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeRemoteError(w http.ResponseWriter, err error) {
	status, code := svcerrors.RemoteHTTPStatus(err)
	writeJSONErrorCause(w, status, code, err)
}
