package sso

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

// loginTicketPrefix and loginTicket are the layout auth.Service.SelectAccount opens: the accounts
// of the login, the jti of the session its select issues, and its expiry in Unix milliseconds.
const loginTicketPrefix = "lt1."

type loginTicket struct {
	Users []string `json:"u"`
	JTI   string   `json:"j"`
	Exp   int64    `json:"e"`
}

// sealTicket writes loginTicketPrefix + base64url(body JSON) + "." + base64url(HMAC(key, prefix + body)),
// the ticket the standard login's choose step hands out, so SelectAccount redeems it on any replica.
func sealTicket(key []byte, t loginTicket) (string, error) {
	b, err := json.Marshal(t)
	if err != nil {
		return "", fmt.Errorf("sso: login ticket: %w", err)
	}
	body := loginTicketPrefix + base64.RawURLEncoding.EncodeToString(b)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}
