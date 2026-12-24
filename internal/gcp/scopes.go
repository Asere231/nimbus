package gcp

import "strings"

// What an OAuth SCOPE permits, beside what IAM allows.
//
// A scope and a role answer different questions. A role says what an
// identity may do; a scope says what a particular TOKEN may do on that
// identity's behalf, which is how a credential handed to one program is
// kept narrower than the account behind it. Google's own words for
// `devstorage.read_only` are "View your data in Google Cloud Storage" --
// a token carrying it must not write, whatever roles the account holds.
//
// Before 2026-12-08 the scope was stored on the minted token
// (`mintedToken.Scope`), echoed back in the token response, and read by
// NOTHING that decides: two hits for `\.Scope` in the whole package, both
// in oauth.go. So the field was a decoration on the one mechanism whose
// entire purpose is to narrow.
//
// # Where the table comes from
//
// The scope strings and the descriptions quoted below are Google's own,
// from "OAuth 2.0 Scopes for Google APIs"
// (developers.google.com/identity/protocols/oauth2/scopes, read
// 2026-12-08). That page lists scopes per API and their descriptions and
// states NO rule relating a scope to IAM permissions -- so the mapping
// from a description to a set of permissions is Nimbus's, derived from the
// wording, which is why the wording is kept here beside each row. Anything
// not on that page is not in this table.
//
// # Additive, which is what makes the gate honest rather than decorative
//
// A token carries a SET of scopes and the question is whether ANY of them
// permits the permission. Measured with gcloud 592.0.0 through a recording
// listener: its JWT-bearer assertion asks for six scopes in one
// space-separated string --
//
//	openid
//	https://www.googleapis.com/auth/userinfo.email
//	https://www.googleapis.com/auth/cloud-platform
//	https://www.googleapis.com/auth/appengine.admin
//	https://www.googleapis.com/auth/sqlservice.login
//	https://www.googleapis.com/auth/compute
//
// -- four of which are not in this table at all. So a rule of "every scope
// must be mapped" would refuse gcloud's own token, while "an unknown scope
// grants nothing" refuses only what nothing permits. The second is both
// correct OAuth semantics and the refusing direction: an unrecognised
// scope cannot widen anything, and an EMPTY set permits nothing, which is
// exactly what a real GCE instance created with no scopes can do.

// scopePrefix is the host and path every Google scope shares. Kept so the
// table below reads as the names people actually write.
const scopePrefix = "https://www.googleapis.com/auth/"

// oauthScope is one row of the table: what Google says it is, and what
// Nimbus therefore lets it do.
type oauthScope struct {
	// description is Google's published wording, verbatim. Kept so the
	// derivation below can be checked against its source rather than
	// taken on trust -- the same reason the EKS access-policy tables carry
	// their page and read date.
	description string
	// service is the permission prefix this scope is about, empty for a
	// scope that spans every service.
	service string
	// readOnly limits it to the read verbs.
	readOnly bool
	// noIAM excludes the permission-management verbs: "Manage your data"
	// is not "Manage your data and permissions", which is the difference
	// between devstorage.read_write and devstorage.full_control.
	noIAM bool
}

// oauthScopes is the table. Every key is a full scope URL, because that is
// what arrives on the wire: the google provider canonicalises the short
// alias `cloud-platform` to the full URL at plan time (measured with
// terraform show -json on examples/terraform/gcp-instance, 2026-12-08), so
// nothing here ever sees the alias.
var oauthScopes = map[string]oauthScope{
	scopePrefix + "cloud-platform": {
		description: "See, edit, configure, and delete your Google Cloud data and see the email address for your Google Account.",
	},
	scopePrefix + "cloud-platform.read-only": {
		description: "View your data across Google Cloud services and see the email address of your Google Account",
		readOnly:    true,
	},
	scopePrefix + "devstorage.read_only": {
		description: "View your data in Google Cloud Storage",
		service:     "storage", readOnly: true,
	},
	scopePrefix + "devstorage.read_write": {
		description: "Manage your data in Google Cloud Storage",
		service:     "storage", noIAM: true,
	},
	scopePrefix + "devstorage.full_control": {
		description: "Manage your data and permissions in Google Cloud Storage",
		service:     "storage",
	},
	scopePrefix + "compute": {
		description: "View and manage your Google Compute Engine resources",
		service:     "compute",
	},
	scopePrefix + "compute.readonly": {
		description: "View your Google Compute Engine resources",
		service:     "compute", readOnly: true,
	},
	scopePrefix + "cloudkms": {
		description: "View and manage your keys and secrets stored in Cloud Key Management Service",
		service:     "cloudkms",
	},
	// Not on that page, but named by every method of the IAM API and of the
	// Service Account Credentials API as one of the two scopes it takes (read
	// 2026-12-24). It is the one gcloud asks for to impersonate an account.
	scopePrefix + "iam": {
		description: "(in the IAM reference, without a description)",
		service:     "iam",
	},
	scopePrefix + "pubsub": {
		description: "View and manage Pub/Sub topics and subscriptions",
		service:     "pubsub",
	},
	scopePrefix + "run": {
		description: "See, edit, configure, and delete your Google Cloud Run data and see the email address for your Google Account",
		service:     "run",
	},
	scopePrefix + "run.readonly": {
		description: "See your Google Cloud Run data and the email address of your Google Account",
		service:     "run", readOnly: true,
	},
}

// scopePermits reports whether a token's scope set permits a permission.
//
// Additive, as above: one scope that permits it is enough, and a scope
// this table does not know permits nothing rather than everything.
func scopePermits(scopes []string, permission string) bool {
	for _, raw := range scopes {
		sc, known := oauthScopes[raw]
		if !known {
			continue
		}
		if sc.service != "" && !strings.HasPrefix(permission, sc.service+".") {
			continue
		}
		if sc.readOnly && !isReadPermission(permission) {
			continue
		}
		if sc.noIAM && isIAMPermission(permission) {
			continue
		}
		return true
	}
	return false
}

// isReadPermission reports whether a permission only looks at something.
//
// The verb is the last component, which `permissionFor` builds as get,
// list, create, update or delete for an ordinary request, or the colon
// verb for a call like `topics/{t}:publish`. `get` and `list` are the
// reads, and so is any colon verb spelled as a get -- `getIamPolicy` is
// the one that matters. Everything else counts as a write, which is the
// refusing direction for a verb nobody has classified.
func isReadPermission(permission string) bool {
	verb := permission
	if i := strings.LastIndex(permission, "."); i >= 0 {
		verb = permission[i+1:]
	}
	return verb == "get" || verb == "list" || strings.HasPrefix(verb, "get")
}

// isIAMPermission reports whether a permission manages permissions rather
// than data: the distinction devstorage.read_write draws against
// devstorage.full_control, whose description is the one that adds "and
// permissions".
func isIAMPermission(permission string) bool {
	return strings.HasSuffix(permission, ".setIamPolicy") ||
		strings.HasSuffix(permission, ".getIamPolicy")
}

// scopesOfToken is the scope set a bearer token carries, and whether the
// token is one Nimbus minted at all.
//
// A credential that is NOT a minted token has no scope and narrows
// nothing: the examples configure the google provider with `access_token =
// "nimbus"`, a literal that resolves through the unrestricted default
// rather than the registry, and a scope is a property of an OAuth token
// rather than of every credential.
func (s *Server) scopesOfToken(token string) (scopes []string, minted bool) {
	if !isMintedToken(token) {
		return nil, false
	}
	v, ok := s.tokens.get(token)
	if !ok {
		return nil, false
	}
	return strings.Fields(v.Scope), true
}
