package bridge

import (
	"encoding/json/v2"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// EncodeError formats a public error already classified by Core. Never take
// raw provider errors here. A committed stream cannot be replaced by JSON.
func EncodeError(id protocol.ID, status int, message string, committed bool) []byte {
	if id == "gemini" {
		doc := object{"error": object{"code": status, "message": message, "status": geminiErrorStatus(status)}}
		body, _ := json.Marshal(doc)
		if !committed {
			return body
		}
		frame := append([]byte("data: "), body...)
		return append(frame, '\n', '\n')
	}
	kind := "routing_error"
	switch status {
	case 429:
		kind = "rate_limit_error"
	case 503:
		kind = "server_error"
	}
	if id == "messages" {
		switch status {
		case 401:
			kind = "authentication_error"
		case 403:
			kind = "permission_error"
		case 404:
			kind = "not_found_error"
		case 413:
			kind = "request_too_large"
		case 429:
			kind = "rate_limit_error"
		case 503, 529:
			kind = "overloaded_error"
		default:
			kind = "api_error"
			if status >= 400 && status < 500 {
				kind = "invalid_request_error"
			}
		}
	}
	doc := object{"error": object{"type": kind, "message": message}}
	if id == "messages" {
		doc["type"] = "error"
	}
	body, _ := json.Marshal(doc)
	if !committed {
		return body
	}
	if id != "messages" {
		return nil
	}
	frame := append([]byte("event: error\ndata: "), body...)
	return append(frame, '\n', '\n')
}
