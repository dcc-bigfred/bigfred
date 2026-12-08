package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/contract"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/cmd"
	svcerrors "github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/errors"
	"github.com/dcc-bigfred/bigfred/pkgs/bigfred/server/validation"
)

const maxHandsetBody = 4096

// HandsetAPIHandler serves /handsets-api/v1, which handsets call themselves. It
// issues no browser session.
type HandsetAPIHandler struct {
	remote       *cmd.Remote
	audit        cmd.AuditPublisher
	failures     *failureLimiter
	codeFailures *failureLimiter
}

// NewHandsetAPIHandler returns the handler. remote is nil while Redis is missing.
func NewHandsetAPIHandler(remote *cmd.Remote, audit cmd.AuditPublisher) *HandsetAPIHandler {
	return &HandsetAPIHandler{
		remote:       remote,
		audit:        audit,
		failures:     newFailureLimiter(handsetFailuresPerKey),
		codeFailures: newFailureLimiter(handsetCodeFailures),
	}
}

// handsetRequest is the part every request has.
type handsetRequest struct {
	UUID string `json:"uuid"`
	Port uint16 `json:"port"`
}

func (q handsetRequest) ref() cmd.HandsetRef { return cmd.HandsetRef{UUID: q.UUID, Port: q.Port} }

type handsetRegisterRequest struct {
	handsetRequest
	Login string `json:"login"`
	PIN   string `json:"pin"`
}

type handsetPairRequest struct {
	handsetRequest
	PairingCode string `json:"pairingCode"`
}

type handsetReportRequest struct {
	handsetRequest
	contract.HandsetReport
}

type handsetPairedResponse struct {
	Token string `json:"token"`
}

// Register handles POST /remotes/register: login and PIN, no code.
func (h *HandsetAPIHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req handsetRegisterRequest
	if !h.decode(w, r, &req, &req.handsetRequest) {
		return
	}
	login := strings.TrimSpace(req.Login)
	if login == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	h.pair(w, r, req.UUID, login, "account", func() (cmd.HandsetPairing, error) {
		// A malformed PIN is a wrong PIN; it is not worth an argon2 run.
		if validation.ValidateUserPIN(req.PIN) != nil {
			return cmd.HandsetPairing{}, svcerrors.ErrInvalidCredentials
		}
		return h.remote.Register(r.Context(), req.ref(), login, req.PIN)
	})
}

// PairWithCode handles POST /remotes/pair-with-code: a code from the web UI.
func (h *HandsetAPIHandler) PairWithCode(w http.ResponseWriter, r *http.Request) {
	var req handsetPairRequest
	if !h.decode(w, r, &req, &req.handsetRequest) {
		return
	}
	now := time.Now()
	if h.codeFailures.blocked(now, "all") {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	h.pair(w, r, req.UUID, "", "code", func() (cmd.HandsetPairing, error) {
		paired, err := h.remote.PairWithCode(r.Context(), req.ref(), req.PairingCode)
		if isCredentialFailure(err) {
			h.codeFailures.fail(now, "all")
		}
		return paired, err
	})
}

// pair is what both ways of pairing share: limit, audit and answer. login is ""
// when the handset has no account; the limit then goes by its UUID.
func (h *HandsetAPIHandler) pair(w http.ResponseWriter, r *http.Request, uuid, login, method string, do func() (cmd.HandsetPairing, error)) {
	subject := login
	if subject == "" {
		subject = uuid
	}
	now, keys := time.Now(), limiterKeys(r, subject)
	if h.failures.blocked(now, keys...) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	paired, err := do()
	if err != nil {
		status, code := svcerrors.HandsetAPIHTTPStatus(err)
		if isCredentialFailure(err) {
			h.failures.fail(now, keys...)
		}
		h.auditPairing(r, paired.LayoutID, cmd.AuditActor{Login: login}, uuid, method, code)
		writeJSONErrorCause(w, status, code, err)
		return
	}
	status := http.StatusOK
	if paired.Created {
		status = http.StatusCreated
		h.auditPairing(r, paired.LayoutID, paired.User, uuid, method, "success")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(handsetPairedResponse{Token: paired.Token})
}

// Report handles POST /remotes/report.
func (h *HandsetAPIHandler) Report(w http.ResponseWriter, r *http.Request) {
	var req handsetReportRequest
	if !h.decode(w, r, &req, &req.handsetRequest) {
		return
	}
	if err := req.HandsetReport.Validate(); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if err := h.remote.Report(r.Context(), req.ref(), token, req.HandsetReport); err != nil {
		status, code := svcerrors.HandsetAPIHTTPStatus(err)
		writeJSONErrorCause(w, status, code, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// decode reads the body into req and checks the common part of it.
func (h *HandsetAPIHandler) decode(w http.ResponseWriter, r *http.Request, req any, common *handsetRequest) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxHandsetBody)
	if err := json.NewDecoder(r.Body).Decode(req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_body")
		return false
	}
	if !contract.ValidHandsetUUID(common.UUID) || common.Port == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_request")
		return false
	}
	if h.remote == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "remote_not_configured")
		return false
	}
	return true
}

func isCredentialFailure(err error) bool {
	if err == nil {
		return false
	}
	status, _ := svcerrors.HandsetAPIHTTPStatus(err)
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

func (h *HandsetAPIHandler) auditPairing(r *http.Request, layoutID uint, actor cmd.AuditActor, uuid, method, result string) {
	if h.audit == nil {
		return
	}
	_ = h.audit.Publish(r.Context(), layoutID, actor, "audit_handset_pairing",
		map[string]string{"handset": uuid, "ip": peerIP(r), "method": method, "result": result})
}
