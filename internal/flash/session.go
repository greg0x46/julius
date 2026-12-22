package flash

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Session is what the owner copies from a signed-in Flash browser session,
// plus the first day to import. It is a credential: store it encrypted and
// never log it.
type Session struct {
	RefreshToken string `json:"refresh_token"`
	// DeviceKey is required by Cognito when the browser was remembered.
	DeviceKey string `json:"device_key,omitempty"`
	// StartDate (YYYY-MM-DD, optional) leaves out earlier movements, so a
	// period already imported from CSV is not counted twice.
	StartDate string `json:"start_date,omitempty"`
}

var errInvalidSession = errors.New("invalid flash session")

// ParseSession accepts the JSON the sign-in snippet copies or a bare refresh token.
func ParseSession(raw string) (Session, error) {
	raw = strings.TrimSpace(raw)
	var s Session
	if strings.HasPrefix(raw, "{") {
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return Session{}, errInvalidSession
		}
		s = Session{RefreshToken: strings.TrimSpace(s.RefreshToken), DeviceKey: strings.TrimSpace(s.DeviceKey)}
	} else {
		s.RefreshToken = strings.Trim(raw, `"'`)
	}
	if len(s.RefreshToken) < 20 || strings.ContainsAny(s.RefreshToken, " \t\r\n") {
		return Session{}, errInvalidSession
	}
	return s, nil
}

// location is the calendar Flash statements are shown in.
func location() *time.Location {
	if loc, err := time.LoadLocation("America/Sao_Paulo"); err == nil {
		return loc
	}
	return time.FixedZone("BRT", -3*60*60)
}
