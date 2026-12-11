package dirsync

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"slices"
	"strings"

	auditlog "bitbucket.org/ttec/humanifyos/internal/admin/audit"
	"bitbucket.org/ttec/humanifyos/internal/admin/data"
	"bitbucket.org/ttec/humanifyos/internal/admin/importer"
	resolve "bitbucket.org/ttec/humanifyos/internal/admin/resolve/directory"
	"bitbucket.org/ttec/humanifyos/internal/admin/store"
)

// The inbound SCIM 2.0 server (RFC 7643 / RFC 7644) of a connection: an IdP provisions the customer's users
// and groups at /scim/v2/{id}/ with the connection's SCIM bearer. Users land in CORE's users through the
// importer (users.json in data mode), the way a directory sync creates them; groups are kept per connection
// and grant the role of the connection's group map to their members.

// Store keys of the SCIM resources (directory.json, beside runs; data mode only, no SQL table yet).
const (
	scimResourcesKey = "scim_resources"
	scimGroupSeqKey  = "next_scim_group_seq"
)

// SCIM resource types.
const (
	ScimUser  = "User"
	ScimGroup = "Group"
)

// Paging of a SCIM list (RFC 7644 §3.4.2.4).
const (
	ScimDefaultCount = 100
	ScimMaxCount     = 200
)

// Audit kinds of the SCIM writes (internal/admin/audit kinds.go).
const (
	kindUserCreated = "user_created"
	kindUserUpdated = "user_updated"
	kindUserStatus  = "user_status"
	kindGrants      = "grants_changed"
	kindDirUpdated  = "directory_updated"
)

// ScimConn is an admitted SCIM request's connection: the record and the base URL of its resources.
type ScimConn struct {
	rec  rec
	Base string
}

// ID is the connection id.
func (c *ScimConn) ID() string { return str(c.rec["id"]) }

func (c *ScimConn) tenant() string { return str(c.rec["tenant_id"]) }

func (c *ScimConn) actor() auditlog.Actor {
	return auditlog.Actor{Name: "SCIM · " + provider(str(c.rec["type"]))}
}

// ScimAdmit admits a SCIM request on the connection id with bearer: an unknown connection, one without a
// SCIM token and a bearer that is not the token are 401; a connection whose scim_enabled is false or that
// is paused is 403. base is the public URL of the connection's SCIM root (…/scim/v2/{id}).
func (s *Service) ScimAdmit(id, bearer, base string) (*ScimConn, error) {
	conn, ok, err := s.connection(id)
	if err != nil {
		return nil, err
	}
	hash := ""
	if ok {
		hash = str(conn["scim_token_hash"])
	}
	if !ok || hash == "" || bearer == "" ||
		subtle.ConstantTimeCompare([]byte(ScimHash(bearer)), []byte(hash)) != 1 {
		return nil, scimErr(http.StatusUnauthorized, "", "the SCIM bearer is not valid for this connection")
	}
	if !resolve.ScimEnabled(conn) {
		return nil, scimErr(http.StatusForbidden, "", "SCIM provisioning is turned off for this connection")
	}
	if str(conn["status"]) == resolve.StatusPaused {
		return nil, scimErr(http.StatusForbidden, "", "the connection is paused")
	}
	return &ScimConn{rec: conn, Base: strings.TrimRight(base, "/")}, nil
}

// ScimServiceProviderConfig is GET /ServiceProviderConfig (RFC 7643 §5).
func ScimServiceProviderConfig(base string) map[string]any {
	off := map[string]any{"supported": false}
	return map[string]any{
		"schemas":          []any{ScimSchemaSPConfig},
		"documentationUri": "https://datatracker.ietf.org/doc/html/rfc7644",
		"patch":            map[string]any{"supported": true},
		"bulk":             map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":           map[string]any{"supported": true, "maxResults": ScimMaxCount},
		"changePassword":   off,
		"sort":             off,
		"etag":             off,
		"authenticationSchemes": []any{map[string]any{
			"type": "oauthbearertoken", "name": "OAuth Bearer Token", "primary": true,
			"description": "The connection's SCIM token, rotated in the Admin console (Directory › SCIM)",
		}},
		"meta": map[string]any{"resourceType": "ServiceProviderConfig", "location": strings.TrimRight(base, "/") + "/ServiceProviderConfig"},
	}
}

// ListQuery is a SCIM list request: an eq filter, startIndex (1-based) and count (ScimDefaultCount when the
// request names none, at most ScimMaxCount).
type ListQuery struct {
	Filter     string
	StartIndex int
	Count      int
	// NoMembers is excludedAttributes=members of a group list.
	NoMembers bool
}

// --------------------------------------------------------------------------------------------- state

// scimState is the connection's SCIM resources as stored.
type scimState struct {
	all   []any
	seq   int
	users []rec
	grps  []rec
}

func (s *Service) scimState(connID string) (scimState, error) {
	obj, err := s.data.Object(Collection)
	if err != nil {
		return scimState{}, err
	}
	st := scimState{all: listOf(obj[scimResourcesKey]), seq: intOf(obj[scimGroupSeqKey])}
	if st.seq < 1 {
		st.seq = 1
	}
	for _, r := range st.all {
		m := objOf(r)
		if str(m["connection_id"]) != connID {
			continue
		}
		switch str(m["resource_type"]) {
		case ScimUser:
			st.users = append(st.users, m)
		case ScimGroup:
			st.grps = append(st.grps, m)
		}
	}
	return st, nil
}

// saveScim replaces the connection's resources of typ with list (the other connections' and the other
// type's are kept); seq > 0 also moves the group sequence. The caller holds s.mu.
func (s *Service) saveScim(c *ScimConn, typ string, list []rec, seq int) error {
	return s.data.Update(Collection, "", c.actor().Name, func(cur data.Record) (data.Mutation, error) {
		out := []any{}
		for _, r := range listOf(cur[scimResourcesKey]) {
			m := objOf(r)
			if str(m["connection_id"]) == c.ID() && str(m["resource_type"]) == typ {
				continue
			}
			out = append(out, r)
		}
		for _, m := range list {
			out = append(out, m)
		}
		body := map[string]any{scimResourcesKey: out}
		if seq > 0 {
			body[scimGroupSeqKey] = seq
		}
		return data.Mutation{Op: data.OpPatch, Body: body}, nil
	})
}

func findRes(list []rec, id string) (rec, int) {
	i := slices.IndexFunc(list, func(m rec) bool { return str(m["id"]) == id })
	if i < 0 {
		return nil, -1
	}
	return list[i], i
}

func (s *Service) user(eid string) (rec, bool) {
	var u rec
	s.data.View(func(idx *data.Indexes) { u = idx.UsersByEID[eid] })
	return u, u != nil
}

// --------------------------------------------------------------------------------------------- representations

func (s *Service) userResource(c *ScimConn, e rec, grps []rec) map[string]any {
	eid := str(e["id"])
	u, _ := s.user(eid)
	groups := []any{}
	for _, g := range grps {
		if slices.Contains(members(g), eid) {
			groups = append(groups, map[string]any{"value": str(g["id"]), "display": str(g["display_name"]), "$ref": c.Base + "/Groups/" + str(g["id"])})
		}
	}
	out := map[string]any{
		"schemas":            []any{ScimSchemaUser, ScimSchemaEnterprise},
		"id":                 eid,
		"userName":           str(e["user_name"]),
		"displayName":        str(u["name"]),
		"name":               map[string]any{"formatted": str(u["name"]), "givenName": str(u["first_name"]), "familyName": str(u["last_name"])},
		"emails":             []any{map[string]any{"value": str(u["email"]), "type": "work", "primary": true}},
		"active":             e["active"] == true,
		"groups":             groups,
		ScimSchemaEnterprise: map[string]any{"employeeNumber": eid},
		"meta":               meta(ScimUser, e, c.Base+"/Users/"+eid),
	}
	if x := str(e["external_id"]); x != "" {
		out["externalId"] = x
	}
	if site := str(u["site"]); site != "" {
		out["addresses"] = []any{map[string]any{"type": "work", "locality": site, "primary": true}}
	}
	return out
}

func groupResource(c *ScimConn, g rec, users []rec, withMembers bool, display func(string) string) map[string]any {
	out := map[string]any{
		"schemas":     []any{ScimSchemaGroup},
		"id":          str(g["id"]),
		"displayName": str(g["display_name"]),
		"meta":        meta(ScimGroup, g, c.Base+"/Groups/"+str(g["id"])),
	}
	if x := str(g["external_id"]); x != "" {
		out["externalId"] = x
	}
	if withMembers {
		ms := []any{}
		for _, eid := range members(g) {
			if r, _ := findRes(users, eid); r != nil {
				ms = append(ms, map[string]any{"value": eid, "display": display(eid), "$ref": c.Base + "/Users/" + eid})
			}
		}
		out["members"] = ms
	}
	return out
}

func meta(typ string, e rec, loc string) map[string]any {
	return map[string]any{"resourceType": typ, "created": str(e["created"]), "lastModified": str(e["last_modified"]), "location": loc}
}

func members(g rec) []string {
	var out []string
	for _, m := range listOf(g["members"]) {
		if v := str(m); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func listResponse(res []any, q ListQuery) map[string]any {
	start := q.StartIndex
	if start < 1 {
		start = 1
	}
	count := min(max(q.Count, 0), ScimMaxCount)
	page := []any{}
	if start-1 < len(res) {
		end := min(start-1+count, len(res))
		page = res[start-1 : end]
	}
	return map[string]any{
		"schemas": []any{ScimSchemaList}, "totalResults": len(res), "startIndex": start,
		"itemsPerPage": len(page), "Resources": page,
	}
}

// --------------------------------------------------------------------------------------------- users

// ScimListUsers is GET /Users: filter by userName, externalId, id, displayName or emails.
func (s *Service) ScimListUsers(_ context.Context, c *ScimConn, q ListQuery) (map[string]any, error) {
	attr, val, err := parseEq(q.Filter)
	if err != nil {
		return nil, err
	}
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	res := []any{}
	for _, e := range st.users {
		r := s.userResource(c, e, st.grps)
		if attr != "" {
			ok, err := userMatches(r, attr, val)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		res = append(res, r)
	}
	return listResponse(res, q), nil
}

func userMatches(r map[string]any, attr, val string) (bool, error) {
	switch fold(attr) {
	case "username":
		return strings.EqualFold(str(r["userName"]), val), nil
	case "externalid":
		return str(r["externalId"]) == val, nil
	case "id":
		return str(r["id"]) == val, nil
	case "displayname":
		return strings.EqualFold(str(r["displayName"]), val), nil
	case "emails", "emails.value":
		return strings.EqualFold(primaryValue(listOf(r["emails"])), val), nil
	}
	return false, scimBad(scimInvalidFilter, "users are filtered by userName, externalId, id, displayName or emails")
}

// ScimGetUser is GET /Users/{uid}.
func (s *Service) ScimGetUser(_ context.Context, c *ScimConn, uid string) (map[string]any, error) {
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	e, _ := findRes(st.users, uid)
	if e == nil {
		return nil, errUserMissing(uid)
	}
	return s.userResource(c, e, st.grps), nil
}

func errUserMissing(uid string) error {
	return scimErr(http.StatusNotFound, "", "no SCIM user %s on this connection", uid)
}

// identity is what a SCIM user resource says about the person, through the connection's attribute map.
type identity struct {
	userName, externalID, eid, name, email, site, lob, program, manager string
	active, activeSet                                                   bool
}

// identityOf reads res through the connection's map (eid, name, email, program, lob, site, manager → the
// IdP attribute), with the SCIM core attributes as the fallback of each.
func identityOf(conn rec, res map[string]any) (identity, error) {
	flat := flatten(res)
	m := objOf(conn["map"])
	get := func(key string, fallbacks ...string) string {
		if attr := str(m[key]); attr != "" {
			if v := flat[fold(attr)]; v != "" {
				return v
			}
		}
		for _, f := range fallbacks {
			if v := flat[fold(f)]; v != "" {
				return v
			}
		}
		return ""
	}
	id := identity{
		userName:   strings.TrimSpace(scalar(lookup(res, "userName"))),
		externalID: strings.TrimSpace(scalar(lookup(res, "externalId"))),
		eid:        get("eid", "employeeNumber", "employeeId"),
		name:       get("name", "displayName", "formatted"),
		email:      get("email", "mail", "emails"),
		site:       get("site", "officeLocation"),
		lob:        get("lob", "department"),
		program:    get("program", "division"),
		manager:    get("manager"),
	}
	if id.name == "" {
		id.name = strings.TrimSpace(flat[fold("givenName")] + " " + flat[fold("familyName")])
	}
	if id.email == "" && strings.Contains(id.userName, "@") {
		id.email = id.userName
	}
	var err error
	if id.active, id.activeSet, err = activeOf(res); err != nil {
		return identity{}, err
	}
	return id, nil
}

// placement is the program and LOB a SCIM user lands in: the lob value through the connection's lob_map
// (an unmapped or quarantined value is 400), in the program holding that LOB (a program attribute must
// name it); with no lob value, the program's first mapped LOB, and with no lob_map at all, the named or the
// only program's first LOB.
func (s *Service) placement(c *ScimConn, id identity) (importer.Program, importer.LOB, error) {
	cust, ok := s.customer(c.tenant())
	if !ok {
		return importer.Program{}, importer.LOB{}, scimBad(scimInvalidValue, "the connection's customer is not in the import catalog")
	}
	lobs := lobMap(c.rec)
	progOK := func(p importer.Program) bool {
		return id.program == "" || strings.EqualFold(p.ID, id.program) || strings.EqualFold(p.Name, id.program) ||
			(p.Code != "" && strings.EqualFold(p.Code, id.program))
	}
	if id.lob != "" && len(lobs) > 0 {
		i := slices.IndexFunc(lobs, func(lv resolve.LobValue) bool { return strings.EqualFold(lv.Value, id.lob) })
		if i < 0 || lobs[i].SubtenantID == nil || *lobs[i].SubtenantID == "" {
			return importer.Program{}, importer.LOB{}, scimBad(scimInvalidValue, "the LOB value is not mapped by the connection's lob_map (quarantined)")
		}
		sub := *lobs[i].SubtenantID
		for _, p := range cust.Programs {
			for _, l := range p.LOBs {
				if l.ID == sub && progOK(p) {
					return p, l, nil
				}
			}
		}
		return importer.Program{}, importer.LOB{}, scimBad(scimInvalidValue, "the mapped LOB is not a LOB of the named program")
	}
	var cands []importer.Program
	for _, p := range cust.Programs {
		if progOK(p) {
			cands = append(cands, p)
		}
	}
	if id.program == "" && len(lobs) > 0 {
		return importer.Program{}, importer.LOB{}, scimBad(scimInvalidValue, "the user names no LOB: the connection's lob_map places every user")
	}
	if len(cands) != 1 && (id.program != "" || len(cands) == 0) {
		return importer.Program{}, importer.LOB{}, scimBad(scimInvalidValue, "the program is not a program of the customer")
	}
	if len(cands) > 1 {
		return importer.Program{}, importer.LOB{}, scimBad(scimInvalidValue, "the customer has several programs: the user names its program or LOB")
	}
	l, ok := landing(cands[0], lobs)
	if !ok {
		return importer.Program{}, importer.LOB{}, scimBad(scimInvalidValue, "no lob_map value reaches a LOB of the program (quarantined)")
	}
	return cands[0], l, nil
}

// ScimCreateUser is POST /Users: the person is created in CORE's users (or a same-customer person with the
// e-mail or employee id is linked), managed by the directory, and kept as a SCIM user of the connection.
func (s *Service) ScimCreateUser(ctx context.Context, c *ScimConn, body map[string]any) (map[string]any, error) {
	id, err := identityOf(c.rec, body)
	if err != nil {
		return nil, err
	}
	if id.userName == "" {
		return nil, scimBad(scimInvalidValue, "userName is required")
	}
	if id.name == "" {
		return nil, scimBad(scimInvalidValue, "displayName or name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(st.users, func(e rec) bool { return strings.EqualFold(str(e["user_name"]), id.userName) }) {
		return nil, scimErr(http.StatusConflict, scimUniqueness, "a SCIM user with this userName exists on the connection")
	}
	tenant := c.tenant()
	existing, err := s.match(tenant, id)
	if err != nil {
		return nil, err
	}
	if existing != "" {
		if e, _ := findRes(st.users, existing); e != nil {
			return nil, scimErr(http.StatusConflict, scimUniqueness, "the person is already a SCIM user of the connection")
		}
	}
	prog, lob, err := s.placement(c, id)
	if err != nil {
		return nil, err
	}
	src, typ := provider(str(c.rec["type"])), str(c.rec["type"])
	batch := "scim-" + c.ID()
	var eid string
	if existing != "" {
		eid = existing
		u, _ := s.user(eid)
		r := recordOf(u, tenant)
		r.Name, r.ProgramID, r.SubtenantID = id.name, &prog.ID, &lob.ID
		r.FirstName, r.LastName = split(id.name)
		if id.email != "" {
			r.Email = id.email
		}
		if id.site != "" {
			r.Site = id.site
		}
		s.supervisor(&r, tenant, id.manager)
		if err := s.importUser(ctx, batch, src, typ, importer.StatusUpdate, r); err != nil {
			return nil, err
		}
		if err := s.audit1(ctx, c, kindUserUpdated, "user", eid, map[string]any{"connection_id": c.ID(), "eid": eid},
			auditlog.UserUpdated(fmt.Sprintf("Linked %s (%s) to %s through SCIM", id.name, eid, src))); err != nil {
			return nil, err
		}
	} else {
		eid = s.freeEid(id.name)
		if id.eid != "" {
			if _, taken := s.user(id.eid); !taken {
				eid = id.eid
			}
		}
		email := id.email
		if email == "" {
			email = emailOf(id.name)
		}
		first, last := split(id.name)
		r := importer.Record{
			Eid: eid, Name: id.name, Email: email, Role: roleLabels["agent"], TenantID: &tenant,
			ProgramID: &prog.ID, SubtenantID: &lob.ID, Site: id.site, FirstName: first, LastName: last,
		}
		s.supervisor(&r, tenant, id.manager)
		if err := s.importUser(ctx, batch, src, typ, importer.StatusNew, r); err != nil {
			return nil, err
		}
		if err := s.audit1(ctx, c, kindUserCreated, "user", eid, map[string]any{"connection_id": c.ID(), "eid": eid},
			auditlog.UserCreated(id.name, eid)); err != nil {
			return nil, err
		}
	}
	now := stamp(s.now())
	e := rec{
		"connection_id": c.ID(), "tenant_id": tenant, "resource_type": ScimUser, "id": eid,
		"user_name": id.userName, "external_id": id.externalID, "active": true, "created": now, "last_modified": now,
	}
	if id.activeSet && !id.active {
		if err := s.deactivate(ctx, c, eid); err != nil {
			return nil, err
		}
		e["active"] = false
	}
	if err := s.saveScim(c, ScimUser, append(st.users, e), 0); err != nil {
		return nil, err
	}
	return s.userResource(c, e, st.grps), nil
}

// match is the same-customer person a SCIM user names by e-mail or employee id; an employee id of another
// customer is 409.
func (s *Service) match(tenant string, id identity) (string, error) {
	var eid string
	var foreign bool
	s.data.View(func(idx *data.Indexes) {
		if id.eid != "" {
			if u, ok := idx.UsersByEID[id.eid]; ok {
				if str(u["tenant_id"]) != tenant {
					foreign = true
					return
				}
				eid = id.eid
				return
			}
		}
		if id.email == "" {
			return
		}
		for k, u := range idx.UsersByEID {
			if str(u["tenant_id"]) == tenant && strings.EqualFold(str(u["email"]), id.email) {
				eid = k
				return
			}
		}
	})
	if foreign {
		return "", scimErr(http.StatusConflict, scimUniqueness, "the employee id belongs to a person of another customer")
	}
	return eid, nil
}

// supervisor sets r's supervisor to the manager value when it is a person of the customer (by employee id or
// e-mail).
func (s *Service) supervisor(r *importer.Record, tenant, manager string) {
	if manager == "" {
		return
	}
	s.data.View(func(idx *data.Indexes) {
		if u, ok := idx.UsersByEID[manager]; ok && str(u["tenant_id"]) == tenant {
			r.SupEid = &manager
			return
		}
		for k, u := range idx.UsersByEID {
			if str(u["tenant_id"]) == tenant && strings.EqualFold(str(u["email"]), manager) {
				k := k
				r.SupEid = &k
				return
			}
		}
	})
}

// recordOf is the importer record that rewrites the user u as it stands.
func recordOf(u rec, tenant string) importer.Record {
	r := importer.Record{
		Eid: str(u["eid"]), Name: str(u["name"]), Email: str(u["email"]), Role: str(u["role"]), TenantID: &tenant,
		Site: str(u["site"]), FirstName: str(u["first_name"]), LastName: str(u["last_name"]),
	}
	if p := str(u["program_id"]); p != "" {
		r.ProgramID = &p
	}
	if l := str(u["subtenant_id"]); l != "" {
		r.SubtenantID = &l
	}
	if sup := str(u["sup_eid"]); sup != "" {
		r.SupEid = &sup
	}
	return r
}

func split(name string) (string, string) {
	first, last, _ := strings.Cut(strings.TrimSpace(name), " ")
	return first, strings.TrimSpace(last)
}

// ScimReplaceUser is PUT /Users/{uid}: the attributes the resource names replace the person's (an absent
// one is kept); active false deprovisions per the connection's deprov, true reactivates.
func (s *Service) ScimReplaceUser(ctx context.Context, c *ScimConn, uid string, body map[string]any) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaceUser(ctx, c, uid, body)
}

// ScimPatchUser is PATCH /Users/{uid}: the operations apply to the user's resource, which then replaces it.
func (s *Service) ScimPatchUser(ctx context.Context, c *ScimConn, uid string, op PatchOp) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	e, _ := findRes(st.users, uid)
	if e == nil {
		return nil, errUserMissing(uid)
	}
	res := s.userResource(c, e, st.grps)
	delete(res, "groups")
	delete(res, "meta")
	if err := applyPatch(res, op.Operations); err != nil {
		return nil, err
	}
	return s.replaceUser(ctx, c, uid, res)
}

func (s *Service) replaceUser(ctx context.Context, c *ScimConn, uid string, body map[string]any) (map[string]any, error) {
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	e, i := findRes(st.users, uid)
	if e == nil {
		return nil, errUserMissing(uid)
	}
	id, err := identityOf(c.rec, body)
	if err != nil {
		return nil, err
	}
	if id.userName != "" && !strings.EqualFold(id.userName, str(e["user_name"])) {
		if slices.ContainsFunc(st.users, func(o rec) bool { return strings.EqualFold(str(o["user_name"]), id.userName) }) {
			return nil, scimErr(http.StatusConflict, scimUniqueness, "a SCIM user with this userName exists on the connection")
		}
		e["user_name"] = id.userName
	}
	if _, ok := body[keyOf(body, "externalId")]; ok {
		e["external_id"] = id.externalID
	}
	u, ok := s.user(uid)
	if !ok {
		return nil, errUserMissing(uid)
	}
	tenant := c.tenant()
	r := recordOf(u, tenant)
	var changes []string
	set := func(label string, cur *string, next string) {
		if next != "" && next != *cur {
			changes = append(changes, fmt.Sprintf("%s set to %s (was %s)", label, next, orNone(*cur)))
			*cur = next
		}
	}
	set("Name", &r.Name, id.name)
	set("E-mail", &r.Email, id.email)
	set("Site", &r.Site, id.site)
	if id.name != "" && id.name == r.Name {
		r.FirstName, r.LastName = split(id.name)
	}
	if id.lob != "" || id.program != "" {
		prog, lob, err := s.placement(c, id)
		if err != nil {
			return nil, err
		}
		if r.SubtenantID == nil || *r.SubtenantID != lob.ID {
			changes = append(changes, "LOB set to "+lob.Name)
		}
		r.ProgramID, r.SubtenantID = &prog.ID, &lob.ID
	}
	if id.manager != "" {
		before := deref(r.SupEid)
		s.supervisor(&r, tenant, id.manager)
		if after := deref(r.SupEid); after != before {
			changes = append(changes, "Supervisor set to "+after)
		}
	}
	if len(changes) > 0 {
		if err := s.importUser(ctx, "scim-"+c.ID(), provider(str(c.rec["type"])), str(c.rec["type"]), importer.StatusUpdate, r); err != nil {
			return nil, err
		}
		if err := s.audit1(ctx, c, kindUserUpdated, "user", uid, map[string]any{"connection_id": c.ID(), "eid": uid},
			auditlog.UserUpdated(changes...)); err != nil {
			return nil, err
		}
	}
	if id.activeSet && id.active != (e["active"] == true) {
		if id.active {
			err = s.reactivate(ctx, c, uid)
		} else {
			err = s.deactivate(ctx, c, uid)
		}
		if err != nil {
			return nil, err
		}
		e["active"] = id.active
	}
	e["last_modified"] = stamp(s.now())
	st.users[i] = e
	if err := s.saveScim(c, ScimUser, st.users, 0); err != nil {
		return nil, err
	}
	return s.userResource(c, e, st.grps), nil
}

// ScimDeleteUser is DELETE /Users/{uid}: the person is deprovisioned per the connection's deprov and stops
// being a SCIM user of the connection (and a member of its groups).
func (s *Service) ScimDeleteUser(ctx context.Context, c *ScimConn, uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.scimState(c.ID())
	if err != nil {
		return err
	}
	e, i := findRes(st.users, uid)
	if e == nil {
		return errUserMissing(uid)
	}
	if e["active"] == true {
		if err := s.deactivate(ctx, c, uid); err != nil {
			return err
		}
	}
	for _, g := range st.grps {
		if slices.Contains(members(g), uid) {
			if err := s.setMembers(ctx, c, g, without(members(g), uid)); err != nil {
				return err
			}
		}
	}
	if err := s.saveScim(c, ScimGroup, st.grps, 0); err != nil {
		return err
	}
	return s.saveScim(c, ScimUser, slices.Delete(st.users, i, i+1), 0)
}

// deactivate is the connection's deprovisioning of eid: disable sets the person inactive, flag leaves the
// person as is and writes a directory_flagged row for an admin's review.
func (s *Service) deactivate(ctx context.Context, c *ScimConn, eid string) error {
	detail := map[string]any{"connection_id": c.ID(), "eid": eid}
	if str(c.rec["deprov"]) == "flag" {
		return s.audit1(ctx, c, kindFlagged, "user", eid, detail, auditlog.DirectoryFlagged(eid))
	}
	return s.setStatus(ctx, c, eid, statusInactive, "Inactive")
}

func (s *Service) reactivate(ctx context.Context, c *ScimConn, eid string) error {
	if u, _ := s.user(eid); str(u["status"]) != statusInactive {
		return nil
	}
	return s.setStatus(ctx, c, eid, "active", "Active")
}

func (s *Service) setStatus(ctx context.Context, c *ScimConn, eid, status, label string) error {
	u, _ := s.user(eid)
	if str(u["status"]) == status {
		return nil
	}
	if err := s.patchUser("scim-"+c.ID(), eid, map[string]any{"status": status, "status_label": label}); err != nil {
		return err
	}
	return s.audit1(ctx, c, kindUserStatus, "user", eid, map[string]any{"connection_id": c.ID(), "eid": eid, "status": status},
		auditlog.UserStatus(str(u["name"]), eid, status))
}

func (s *Service) audit1(ctx context.Context, c *ScimConn, kind, typ, id string, detail map[string]any, text auditlog.Sentence) error {
	e := auditlog.Entry{Kind: kind, EntityType: typ, EntityID: id, Detail: detail, Scope: store.Scope{TenantID: c.tenant()}}
	text.Apply(&e)
	return s.writeAudit(ctx, c.actor(), c.tenant(), e)
}

// --------------------------------------------------------------------------------------------- groups

// ScimListGroups is GET /Groups: filter by displayName, externalId or id.
func (s *Service) ScimListGroups(_ context.Context, c *ScimConn, q ListQuery) (map[string]any, error) {
	attr, val, err := parseEq(q.Filter)
	if err != nil {
		return nil, err
	}
	match := func(rec) bool { return true }
	switch fold(attr) {
	case "":
	case "displayname":
		match = func(g rec) bool { return strings.EqualFold(str(g["display_name"]), val) }
	case "externalid":
		match = func(g rec) bool { return str(g["external_id"]) == val }
	case "id":
		match = func(g rec) bool { return str(g["id"]) == val }
	default:
		return nil, scimBad(scimInvalidFilter, "groups are filtered by displayName, externalId or id")
	}
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	res := []any{}
	for _, g := range st.grps {
		if match(g) {
			res = append(res, groupResource(c, g, st.users, !q.NoMembers, s.displayOf))
		}
	}
	return listResponse(res, q), nil
}

func (s *Service) displayOf(eid string) string {
	u, _ := s.user(eid)
	return str(u["name"])
}

// ScimGetGroup is GET /Groups/{gid}.
func (s *Service) ScimGetGroup(_ context.Context, c *ScimConn, gid string, withMembers bool) (map[string]any, error) {
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	g, _ := findRes(st.grps, gid)
	if g == nil {
		return nil, errGroupMissing(gid)
	}
	return groupResource(c, g, st.users, withMembers, s.displayOf), nil
}

func errGroupMissing(gid string) error {
	return scimErr(http.StatusNotFound, "", "no SCIM group %s on this connection", gid)
}

// memberIDs are the user ids of a group resource's members: each a SCIM user of the connection (400 else).
// members is a list, or one {value, display} object; null is no members.
func memberIDs(res map[string]any, users []rec) ([]string, bool, error) {
	raw, ok := res[keyOf(res, "members")]
	if !ok {
		return nil, false, nil
	}
	list, isList := anyList(raw)
	switch {
	case isList || raw == nil:
	case objOf(raw) != nil:
		list = []any{raw}
	default:
		return nil, true, scimBad(scimInvalidValue, "members must be a list of {value} objects")
	}
	out := []string{}
	for _, m := range list {
		v := scalar(lookup(objOf(m), "value"))
		if e, _ := findRes(users, v); e == nil {
			return nil, true, scimBad(scimInvalidValue, "member %s is not a SCIM user of this connection", v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, true, nil
}

// ScimCreateGroup is POST /Groups. A group the connection's group map names grants its role to the members.
func (s *Service) ScimCreateGroup(ctx context.Context, c *ScimConn, body map[string]any) (map[string]any, error) {
	name := strings.TrimSpace(scalar(lookup(body, "displayName")))
	if name == "" {
		return nil, scimBad(scimInvalidValue, "displayName is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(st.grps, func(g rec) bool { return strings.EqualFold(str(g["display_name"]), name) }) {
		return nil, scimErr(http.StatusConflict, scimUniqueness, "a SCIM group with this displayName exists on the connection")
	}
	ms, _, err := memberIDs(body, st.users)
	if err != nil {
		return nil, err
	}
	now := stamp(s.now())
	g := rec{
		"connection_id": c.ID(), "tenant_id": c.tenant(), "resource_type": ScimGroup, "id": fmt.Sprintf("SG-%04d", st.seq),
		"display_name": name, "external_id": strings.TrimSpace(scalar(lookup(body, "externalId"))),
		"members": []any{}, "created": now, "last_modified": now,
	}
	if err := s.audit1(ctx, c, kindDirUpdated, "connection", c.ID(), map[string]any{"connection_id": c.ID(), "group_id": str(g["id"])},
		textOf(fmt.Sprintf("SCIM created the group %s on the %s connection", name, provider(str(c.rec["type"]))))); err != nil {
		return nil, err
	}
	if err := s.setMembers(ctx, c, g, ms); err != nil {
		return nil, err
	}
	if err := s.saveScim(c, ScimGroup, append(st.grps, g), st.seq+1); err != nil {
		return nil, err
	}
	return groupResource(c, g, st.users, true, s.displayOf), nil
}

// ScimReplaceGroup is PUT /Groups/{gid}: displayName and members replace the group's (absent members keep
// them).
func (s *Service) ScimReplaceGroup(ctx context.Context, c *ScimConn, gid string, body map[string]any) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaceGroup(ctx, c, gid, body)
}

// ScimPatchGroup is PATCH /Groups/{gid}: the operations apply to the group's resource (members add / remove
// by value), which then replaces it.
func (s *Service) ScimPatchGroup(ctx context.Context, c *ScimConn, gid string, op PatchOp) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	g, _ := findRes(st.grps, gid)
	if g == nil {
		return nil, errGroupMissing(gid)
	}
	res := groupResource(c, g, st.users, true, s.displayOf)
	delete(res, "meta")
	if err := applyPatch(res, op.Operations); err != nil {
		return nil, err
	}
	if _, ok := res["members"]; !ok {
		res["members"] = []any{}
	}
	return s.replaceGroup(ctx, c, gid, res)
}

func (s *Service) replaceGroup(ctx context.Context, c *ScimConn, gid string, body map[string]any) (map[string]any, error) {
	st, err := s.scimState(c.ID())
	if err != nil {
		return nil, err
	}
	g, i := findRes(st.grps, gid)
	if g == nil {
		return nil, errGroupMissing(gid)
	}
	if name := strings.TrimSpace(scalar(lookup(body, "displayName"))); name != "" && name != str(g["display_name"]) {
		if slices.ContainsFunc(st.grps, func(o rec) bool { return str(o["id"]) != gid && strings.EqualFold(str(o["display_name"]), name) }) {
			return nil, scimErr(http.StatusConflict, scimUniqueness, "a SCIM group with this displayName exists on the connection")
		}
		old, cur := str(g["display_name"]), members(g)
		// Members granted by the old name lose that grant's lock; the same members take the new name's role below.
		if err := s.setMembers(ctx, c, g, nil); err != nil {
			return nil, err
		}
		g["display_name"] = name
		if err := s.audit1(ctx, c, kindDirUpdated, "connection", c.ID(), map[string]any{"connection_id": c.ID(), "group_id": gid},
			textOf(fmt.Sprintf("SCIM renamed the group %s to %s on the %s connection", old, name, provider(str(c.rec["type"]))))); err != nil {
			return nil, err
		}
		if err := s.setMembers(ctx, c, g, cur); err != nil {
			return nil, err
		}
	}
	if _, ok := body[keyOf(body, "externalId")]; ok {
		g["external_id"] = strings.TrimSpace(scalar(lookup(body, "externalId")))
	}
	if ms, ok, err := memberIDs(body, st.users); err != nil {
		return nil, err
	} else if ok {
		if err := s.setMembers(ctx, c, g, ms); err != nil {
			return nil, err
		}
	}
	g["last_modified"] = stamp(s.now())
	st.grps[i] = g
	if err := s.saveScim(c, ScimGroup, st.grps, 0); err != nil {
		return nil, err
	}
	return groupResource(c, g, st.users, true, s.displayOf), nil
}

// ScimDeleteGroup is DELETE /Groups/{gid}: its members lose the group's role lock.
func (s *Service) ScimDeleteGroup(ctx context.Context, c *ScimConn, gid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.scimState(c.ID())
	if err != nil {
		return err
	}
	g, i := findRes(st.grps, gid)
	if g == nil {
		return errGroupMissing(gid)
	}
	if err := s.setMembers(ctx, c, g, nil); err != nil {
		return err
	}
	if err := s.audit1(ctx, c, kindDirUpdated, "connection", c.ID(), map[string]any{"connection_id": c.ID(), "group_id": gid},
		textOf(fmt.Sprintf("SCIM deleted the group %s on the %s connection", str(g["display_name"]), provider(str(c.rec["type"]))))); err != nil {
		return err
	}
	return s.saveScim(c, ScimGroup, slices.Delete(st.grps, i, i+1), 0)
}

// groupRole is the CORE role the connection's group map gives the group name, "" when it maps none.
func groupRole(conn rec, name string) string {
	for _, g := range listOf(conn["groups"]) {
		if m := objOf(g); strings.EqualFold(str(m["group"]), name) {
			return str(m["role"])
		}
	}
	return ""
}

// setMembers makes next the members of g: an added member of a mapped group takes the group's role (locked
// to the group), a removed one loses the lock the group held.
func (s *Service) setMembers(ctx context.Context, c *ScimConn, g rec, next []string) error {
	cur := members(g)
	name := str(g["display_name"])
	role := groupRole(c.rec, name)
	for _, eid := range cur {
		if slices.Contains(next, eid) {
			continue
		}
		if u, ok := s.user(eid); ok && strings.EqualFold(str(u["role_lock_group"]), name) {
			if err := s.patchUser("scim-"+c.ID(), eid, map[string]any{"role_lock_group": nil}); err != nil {
				return err
			}
			if err := s.audit1(ctx, c, kindGrants, "user", eid, map[string]any{"connection_id": c.ID(), "eid": eid, "group": name},
				auditlog.GrantsChanged(str(u["name"]), eid, "removed from "+name)); err != nil {
				return err
			}
		}
	}
	for _, eid := range next {
		if slices.Contains(cur, eid) {
			continue
		}
		label, mapped := roleLabels[role]
		u, ok := s.user(eid)
		if !mapped || !ok {
			continue
		}
		r := recordOf(u, c.tenant())
		r.Role = label
		if err := s.importUser(ctx, "scim-"+c.ID(), provider(str(c.rec["type"])), str(c.rec["type"]), importer.StatusUpdate, r); err != nil {
			return err
		}
		if err := s.patchUser("scim-"+c.ID(), eid, map[string]any{"role_lock_group": name, "role_locked": true}); err != nil {
			return err
		}
		if err := s.audit1(ctx, c, kindGrants, "user", eid, map[string]any{"connection_id": c.ID(), "eid": eid, "group": name, "role": role},
			auditlog.GrantsChanged(str(u["name"]), eid, fmt.Sprintf("%s through %s", label, name))); err != nil {
			return err
		}
	}
	list := make([]any, 0, len(next))
	for _, eid := range next {
		list = append(list, eid)
	}
	g["members"] = list
	return nil
}

func without(list []string, v string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(x string) bool { return x == v })
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func textOf(s string) auditlog.Sentence {
	return auditlog.Sentence{Text: s, HTML: auditlog.EscapeText(s)}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
