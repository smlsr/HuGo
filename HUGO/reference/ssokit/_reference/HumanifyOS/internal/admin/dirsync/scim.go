package dirsync

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"

	auditlog "bitbucket.org/ttec/humanifyos/internal/admin/audit"
	"bitbucket.org/ttec/humanifyos/internal/admin/data"
	resolve "bitbucket.org/ttec/humanifyos/internal/admin/resolve/directory"
	"bitbucket.org/ttec/humanifyos/internal/admin/store"
	"bitbucket.org/ttec/humanifyos/internal/admin/stub"
	"bitbucket.org/ttec/humanifyos/pkg/common"
	admin "bitbucket.org/ttec/humanifyos/pkg/contracts/admin"
)

// ScimTokenPrefix starts every SCIM bearer the rotation mints.
const ScimTokenPrefix = "scim_"

// ScimPath is the SCIM base of a connection under the gateway's public origin.
const ScimPath = "/scim/v2/"

// CodeScimDisabled is 409: a token rotation on a connection whose scim_enabled is false.
const CodeScimDisabled = "scim_disabled"

// RotateScim is dirScimToken: a new SCIM bearer for the connection, answered once. Only its sha256 is kept
// (scim_token_hash) with scim_rotated_at and scim_url; the token goes to no log, audit detail or later
// answer. origin is the gateway's public origin the SCIM URL is composed under. A connection with
// scim_enabled false is 409 scim_disabled and nothing is stored. ADMIN_SCIM_ENDPOINT=live mints the token
// for the built-in SCIM 2.0 server (scimserver.go), unmarked; stub keeps stub.SCIM's branch.
func (s *Service) RotateScim(ctx context.Context, c resolve.Caller, id, origin string) (admin.ScimToken, error) {
	conn, err := s.find(c, id)
	if err != nil {
		return admin.ScimToken{}, err
	}
	if !resolve.ScimEnabled(conn) {
		return admin.ScimToken{}, errScimDisabled(id)
	}
	url := func(id string) string { return strings.TrimRight(origin, "/") + ScimPath + id }
	var tok admin.ScimToken
	if s.cfg.Stub.ScimEndpoint == stub.ModeLive {
		tok, err = s.mint(url(id))
	} else {
		var rot stub.Rotation
		rot, err = stub.NewSCIM(s.cfg.Stub, url, s.now, s.entropy).Rotate(ctx, id)
		tok = rot.Token
	}
	if err != nil {
		return admin.ScimToken{}, err
	}
	tok.Token = ScimTokenPrefix + tok.Token
	err = s.data.Update(Collection, id, startedBy(actorOf(c)), func(cur data.Record) (data.Mutation, error) {
		if cur == nil {
			return data.Mutation{}, common.ErrNotFound().WithPointer("/id")
		}
		return data.Mutation{Op: data.OpPatch, Body: map[string]any{
			"scim_token_hash": ScimHash(tok.Token), "scim_rotated_at": stamp(tok.RotatedAt), "scim_url": tok.Url,
			"version": bumped(cur),
		}}, nil
	})
	if err != nil {
		return admin.ScimToken{}, err
	}
	tenant := str(conn["tenant_id"])
	e := auditlog.Entry{
		Kind: kindScim, EntityType: "connection", EntityID: id,
		Detail: map[string]any{"connection_id": id}, Scope: store.Scope{TenantID: tenant},
	}
	auditlog.ScimRotated(str(conn["tenant_label"])).Apply(&e)
	if err := s.writeAudit(ctx, actorOf(c), tenant, e); err != nil {
		return admin.ScimToken{}, err
	}
	return tok, nil
}

// mint is the live rotation: 32 random bytes in hex, under the built-in server's URL.
func (s *Service) mint(url string) (admin.ScimToken, error) {
	src := s.entropy
	if src == nil {
		src = rand.Reader
	}
	raw := make([]byte, 32)
	if _, err := io.ReadFull(src, raw); err != nil {
		return admin.ScimToken{}, common.ErrInternal()
	}
	return admin.ScimToken{Token: hex.EncodeToString(raw), Url: url, RotatedAt: s.now()}, nil
}

// ScimTest is dirScimTest: whether the connection's inbound SCIM endpoint would admit an IdP now: enabled,
// a bearer set and the connection not paused. It changes nothing.
func (s *Service) ScimTest(_ context.Context, c resolve.Caller, id string) (resolve.TestResult, error) {
	conn, err := s.find(c, id)
	if err != nil {
		return resolve.TestResult{}, err
	}
	res := resolve.TestResult{Status: str(conn["status"])}
	switch {
	case !resolve.ScimEnabled(conn):
		res.Detail = "SCIM provisioning is turned off for this connection"
	case res.Status == resolve.StatusPaused:
		res.Detail = "The connection is paused: the SCIM endpoint refuses every request until it is resumed"
	case str(conn["scim_token_hash"]) == "":
		res.Detail = "No SCIM token is set: rotate one and give it to the identity provider"
	default:
		res.Ok = true
		res.Detail = "SCIM endpoint ready at " + str(conn["scim_url"])
	}
	return res, nil
}

// ScimHash is scim_token_hash of a token: its sha256, hex.
func ScimHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func errScimDisabled(id string) error {
	return &common.Error{
		Class: common.ClassConflict, Code: CodeScimDisabled,
		Message: "SCIM provisioning is turned off for the connection " + id + "; set scim_enabled before a rotation",
		Details: map[string]any{"scim_enabled": false},
	}
}
