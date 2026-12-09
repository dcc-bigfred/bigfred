package errors

import "errors"

const (
	CodeRemoteProtocolUnknown = "remote_protocol_unknown"
	CodeRemoteSessionNotFound = "remote_session_not_found"

	CodeHandsetStationNotFound = "station_not_found"
	CodeHandsetPairingCode     = "invalid_pairing_code"
	CodeHandsetToken           = "invalid_token"
)

var (
	ErrRemoteProtocolUnknown = errors.New(CodeRemoteProtocolUnknown)
	ErrRemoteSessionNotFound = errors.New(CodeRemoteSessionNotFound)

	// Handset API.
	ErrHandsetStationNotFound = errors.New(CodeHandsetStationNotFound)
	ErrHandsetPairingCode     = errors.New(CodeHandsetPairingCode)
	ErrHandsetToken           = errors.New(CodeHandsetToken)
)
