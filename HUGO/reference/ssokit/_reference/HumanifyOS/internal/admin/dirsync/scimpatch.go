package dirsync

import "bitbucket.org/ttec/humanifyos/pkg/lib/sso/scim"

// SCIM schema and message URNs (RFC 7643 §8.7, RFC 7644 §3).
const (
	ScimSchemaUser       = scim.SchemaUser
	ScimSchemaGroup      = scim.SchemaGroup
	ScimSchemaEnterprise = scim.SchemaEnterprise
	ScimSchemaSPConfig   = scim.SchemaSPConfig
	ScimSchemaList       = scim.SchemaList
	ScimSchemaPatchOp    = scim.SchemaPatchOp
	ScimSchemaError      = scim.SchemaError
)

// scimType values of a ScimError (RFC 7644 §3.12).
const (
	scimInvalidFilter = scim.InvalidFilter
	scimInvalidValue  = scim.InvalidValue
	scimUniqueness    = scim.Uniqueness
)

// ScimError is a SCIM error response (RFC 7644 §3.12): the HTTP status, scimType when the status is 400 or
// 409, and a detail that names no attribute value.
type ScimError = scim.Error

// PatchOp is a SCIM PATCH request (RFC 7644 §3.5.2).
type PatchOp = scim.PatchOp

// PatchOperation is one operation of a PatchOp.
type PatchOperation = scim.PatchOperation

func scimErr(status int, typ, format string, a ...any) error {
	return scim.Err(status, typ, format, a...)
}

func scimBad(typ, format string, a ...any) error { return scim.Bad(typ, format, a...) }

// The SCIM protocol layer lives in pkg/lib/sso/scim; these are its names in this package.
var (
	parseEq      = scim.ParseEq
	applyPatch   = scim.ApplyPatch
	anyList      = scim.AnyList
	keyOf        = scim.KeyOf
	lookup       = scim.Lookup
	scalar       = scim.Scalar
	flatten      = scim.Flatten
	primaryValue = scim.PrimaryValue
	activeOf     = scim.ActiveOf
)
