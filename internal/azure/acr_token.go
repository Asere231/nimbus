package azure

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// The registry's token server: the thing that makes ACR's credentials
// decide something.
//
// Until this existed the credentials were decorative, and the comment on
// `registryAction` said so: `registry:2` ran open, anything was accepted,
// and a Kubernetes imagePullSecret built from `listCredentials` worked
// because nothing checked it. That is this project's recurring worst case --
// a mechanism that looks wired and is not -- and it is the same shape as an
// unsigned AWS request resolving to the account root, or a malformed Azure
// SAS being demoted to anonymous.
//
// The route is `REGISTRY_AUTH=token`, which the roadmap identified after the
// obvious one turned out to be closed: `REGISTRY_AUTH=htpasswd` accepts
// BCRYPT ONLY (measured on registry 2.8.3; MD5-crypt and SHA-1 lines both
// answer 401 "authentication failure" naming no format) and the standard
// library has no bcrypt. Token auth needs only RSA, SHA-256, x509 and JSON.
//
// How the dance goes, which is worth having written down because three
// different programs take part:
//
//  1. a client asks the registry for something; the registry answers 401
//     with `WWW-Authenticate: Bearer realm="...",service="..."`.
//  2. the CLIENT -- the Docker daemon, or containerd inside a k3s node --
//     fetches that realm with HTTP Basic auth, naming the scope it wants.
//  3. Nimbus checks the Basic credentials against the registry's own
//     derived admin password and answers with an RS256 JWT.
//  4. the client retries with `Authorization: Bearer <jwt>`; the registry
//     verifies the signature against its `rootcertbundle` and reads the
//     `access` claim to decide.
//
// Two facts about step 2 decided where this endpoint lives, both measured
// against Docker Desktop 29.9.2 before a line was written:
//
//   - The realm is fetched by the DAEMON, which on macOS and Windows runs in
//     its own VM, and from there a host process is NOT reachable at
//     `localhost`: a realm on `http://localhost:<port>` times out
//     ("request canceled while waiting for connection"), even though
//     `docker push localhost:5001/...` reaches the published registry port
//     perfectly. `host.docker.internal` DOES reach it -- the host listener
//     logged the request with its Basic header -- so that is the host in the
//     realm. The gateway address 192.168.65.254 timed out as well, so it is
//     the name that works and not merely an address.
//   - It has to be PLAIN HTTP. The fetcher is the daemon or containerd, and
//     neither trusts the Nimbus CA -- their trust stores are inside that
//     same VM, out of reach. So Azure gets a second listener serving the
//     same handler over HTTP, exactly as AWS gets a second one serving the
//     same handler over TLS for its OIDC issuer, and for the mirror-image
//     reason.
const registryTokenPath = "/acr/oauth2/token"

// registryTokenTTL is how long an issued token lives. Five minutes is what
// real registries use: long enough for a large push, short enough that a
// leaked token is not a standing grant. It also means a certificate rolled
// between restarts costs at most one refresh.
const registryTokenTTL = 5 * time.Minute

// serveRegistryToken answers the realm. It is routed BEFORE anything looks
// at ARM paths or at authorization, because the Basic credentials in the
// request ARE the credential being checked -- there is no caller identity to
// resolve yet, which is the same reason AWS routes
// `AssumeRoleWithWebIdentity` ahead of its SigV4 dispatch.
func (s *Server) serveRegistryToken(w http.ResponseWriter, r *http.Request) {
	if s.signingKey == nil || s.registryTokenDER == nil {
		// Said plainly rather than answered with an unsigned token. A
		// registry handed one refuses every pull with an authentication
		// error that names nothing.
		registryTokenError(w, 503, "Nimbus has no signing key, so it cannot issue registry tokens")
		return
	}
	q := r.URL.Query()
	service := q.Get("service")

	user, password, ok := r.BasicAuth()
	if !ok {
		// The realm is reachable without credentials on purpose -- a
		// client discovers it from the 401 -- so the refusal has to be a
		// 401 of its own, or the client has nothing to retry with.
		registryTokenError(w, 401, "the registry token endpoint needs Basic credentials")
		return
	}
	reg := s.registryForCredentials(user, password)
	if reg == nil {
		// One refusal for a username that is not a registry and for a
		// password that is wrong, deliberately: telling them apart lets
		// anyone enumerate registry names.
		registryTokenError(w, 401, "the registry username or password is wrong")
		return
	}
	if service != "" && !eq(service, reg.Name) && !eq(service, reg.LoginServer()) {
		registryTokenError(w, 401,
			"these credentials are for registry %q, not for service %q", reg.Name, service)
		return
	}

	// Every scope the client asked for is granted, because the credential
	// it presented is the registry's ADMIN credential and in real ACR that
	// is exactly what the admin user holds. What this endpoint adds is that
	// a caller without it now gets nothing -- scoping down a single
	// all-powerful credential would be inventing a permission model ACR
	// does not have here.
	access := registryAccess(q["scope"])

	tok, err := s.signRegistryToken(reg, user, service, access)
	if err != nil {
		registryTokenError(w, 500, "could not sign a registry token: %v", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": tok,
		// Both names, because the two clients read different ones:
		// containerd takes `token` and newer Docker daemons take
		// `access_token`. A client that finds neither reports a generic
		// failure rather than the 401 it would know how to act on.
		"token":      tok,
		"expires_in": int(registryTokenTTL.Seconds()),
		"issued_at":  time.Now().UTC().Format(time.RFC3339),
	})
}

// registryForCredentials finds the registry a username and password name.
//
// The username is the registry name, as `listCredentials` reports it, and
// either of the two passwords is accepted -- which is what makes a second
// password useful at all, since its whole purpose in ACR is rotating one
// while the other still works.
func (s *Server) registryForCredentials(user, password string) *registry {
	for _, res := range s.store.List(nil) {
		if !eq(res.Type, typeRegistry) || !eq(res.Name, user) {
			continue
		}
		for _, which := range []string{"1", "2"} {
			want := registryPassword(res.ID, which)
			// Constant time, because this is the one comparison in the
			// package that decides access. Cheap, and it costs nothing to
			// be right about.
			if subtle.ConstantTimeCompare([]byte(password), []byte(want)) == 1 {
				if reg := s.registries.get(res.ID); reg != nil {
					return reg
				}
				// The resource exists and its container does not, which is
				// an un-adopted registry rather than a bad credential.
				return &registry{ResourceID: res.ID, Name: res.Name}
			}
		}
	}
	return nil
}

// registryAccess turns the scopes a client asked for into the `access` claim
// the registry reads.
//
// A scope is `type:name:action[,action]`, and a name legitimately contains
// colons -- a repository may be `team:app` -- so it is split from the ENDS
// rather than on every colon: the first field is the type and the last is
// the action list. Splitting on every colon turns `repository:team:app:pull`
// into a scope for a repository called `team`, which a client then cannot
// push to for a reason nothing explains.
func registryAccess(scopes []string) []any {
	var out []any
	for _, raw := range scopes {
		// One parameter may carry several scopes separated by spaces, which
		// is how a client asks for two repositories in one token.
		for _, scope := range strings.Fields(raw) {
			first := strings.Index(scope, ":")
			last := strings.LastIndex(scope, ":")
			if first < 0 || last == first {
				continue
			}
			var actions []string
			for _, a := range strings.Split(scope[last+1:], ",") {
				if a = strings.TrimSpace(a); a != "" {
					actions = append(actions, a)
				}
			}
			if len(actions) == 0 {
				continue
			}
			out = append(out, map[string]any{
				"type":    scope[:first],
				"name":    scope[first+1 : last],
				"actions": actions,
			})
		}
	}
	return out
}

// signRegistryToken builds the JWT the registry verifies.
//
// The header carries `x5c`, the signing certificate as base64 DER, which is
// how the registry gets from a signature to a key it can check against its
// rootcertbundle. The alternative, libtrust's `kid` fingerprint, is a
// base32 format of Docker's own invention; x5c is ordinary JOSE and the
// certificate has to exist either way.
func (s *Server) signRegistryToken(reg *registry, account, service string, access []any) (string, error) {
	now := time.Now().UTC()
	if service == "" {
		service = reg.Name
	}
	header := map[string]any{
		"typ": "JWT",
		"alg": "RS256",
		"x5c": []string{base64.StdEncoding.EncodeToString(s.registryTokenDER)},
	}
	claims := map[string]any{
		"iss": registryTokenIssuer,
		"sub": account,
		"aud": service,
		"nbf": now.Add(-30 * time.Second).Unix(),
		"iat": now.Unix(),
		"exp": now.Add(registryTokenTTL).Unix(),
		// A unique id per token. The registry does not check it, but a
		// token without one is identical to the previous token issued in
		// the same second, which makes two pushes indistinguishable in any
		// log that records it.
		"jti":    registryJTI(reg.ResourceID, now),
		"access": access,
	}
	if access == nil {
		// An empty ARRAY, not null: this is the field a client reads to
		// find out what it was granted, and present-and-null is not the
		// same as empty -- the Pub/Sub lesson, with Nimbus emitting.
		claims["access"] = []any{}
	}
	signingInput, err := joseSigningInput(header, claims)
	if err != nil {
		return "", err
	}
	sig, err := s.signingKey.SignRS256([]byte(signingInput))
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// registryTokenIssuer is what the registry is configured to expect in `iss`,
// and the two must agree exactly or every token is refused.
const registryTokenIssuer = "nimbus"

func joseSigningInput(header, claims map[string]any) (string, error) {
	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(h) + "." +
		base64.RawURLEncoding.EncodeToString(c), nil
}

func registryJTI(id string, now time.Time) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", strings.ToLower(id), now.UnixNano())))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// registryTokenError answers in the shape the registry's own token server
// uses, which is what a Docker client is written to read.
func registryTokenError(w http.ResponseWriter, status int, format string, args ...any) {
	if status == 401 {
		// Without a challenge a client treats a 401 from the token
		// endpoint as final rather than as something to retry with
		// credentials.
		w.Header().Set("WWW-Authenticate", `Basic realm="nimbus-registry"`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"errors": []any{map[string]any{
			"code":    "UNAUTHORIZED",
			"message": fmt.Sprintf(format, args...),
		}},
	})
}
