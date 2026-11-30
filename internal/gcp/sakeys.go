package gcp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"time"
)

// Service-account keys: the credential that makes OAuth reachable at all.
//
// # Why a key file is the whole mechanism
//
// `google-auth` REQUIRES `token_uri` from the key file -- its own loader
// says `require=["client_email", "token_uri"]` -- and POSTs the JWT-bearer
// flow to whatever it finds there. So unlike every other GCP surface,
// OAuth needs no `*_custom_endpoint`: the credential names its own
// endpoint, and a key Nimbus issues points back at Nimbus. Measured with
// gcloud 592.0.0 and the google provider 6.x before any of this was
// written; see docs/prompts/m26-gcp-oauth.md.
//
// # Only the public half is kept
//
// Real GCP returns the private key once, at create, and never again --
// it keeps only the public half. Nimbus does the same, which is both
// faithful and exactly what verification needs: nothing persisted can
// leak a usable credential, and `TestNoPrivateKeyMaterialIsReadBack`
// walks every response to say so.
//
// # Keys live ON the service account
//
// Not as a resource of their own. Three reasons, and the third is the one
// that decided it: a key is a property of an account rather than a thing
// in an architecture, so drawing one in the graph would be noise; it
// persists and is deleted with its account, so there is no cascade to get
// wrong; and an in-memory index beside the store is the shape that broke
// CloudWatch log groups across a restart. One place, no index.
//
// Two keys created at once on one account is a classic lost update, so
// every write goes through `core.Store.Update`, which holds the store's
// lock across read-change-write.

// saKey is one key, as Nimbus keeps it: public half only.
type saKey struct {
	ID string `json:"id"`
	// PublicKey is PKIX PEM. The private half is returned once, at create,
	// and never stored.
	PublicKey string `json:"publicKey"`
	Algorithm string `json:"algorithm"`
	Created   string `json:"created"`
	Expires   string `json:"expires"`
}

// keyLifetime is what real GCP gives a user-managed key: ten years. A
// client reads validBeforeTime and a short one would expire mid-session.
const keyLifetime = 10 * 365 * 24 * time.Hour

// serveServiceAccountKeys handles .../serviceAccounts/{email}/keys[/{id}].
func (s *Server) serveServiceAccountKeys(w http.ResponseWriter, r *http.Request, email string, rest []string) string {
	sa, aerr := s.loadServiceAccount(email)
	if aerr != nil {
		writeError(w, aerr)
		return "iam keys: " + aerr.Message
	}

	switch {
	case len(rest) == 0 && r.Method == http.MethodGet:
		return s.listServiceAccountKeys(w, sa.Email)
	case len(rest) == 0 && r.Method == http.MethodPost:
		return s.createServiceAccountKey(w, r, sa)
	case len(rest) == 1 && r.Method == http.MethodGet:
		return s.getServiceAccountKey(w, sa.Email, rest[0])
	case len(rest) == 1 && r.Method == http.MethodDelete:
		return s.deleteServiceAccountKey(w, sa.Email, rest[0])
	}
	writeError(w, notFound("no such key operation"))
	return "iam keys: unrouted"
}

func (s *Server) createServiceAccountKey(w http.ResponseWriter, r *http.Request, sa *serviceAccount) string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		writeError(w, internalError(err))
		return "iam keys: generate"
	}
	// A hex id, as real GCP uses, and decided once at create -- so it is
	// stored rather than derived. It becomes the key file's
	// `private_key_id`, which is the assertion's `kid`, which is how the
	// token endpoint finds the public half again.
	id := hexID(40)

	privDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		writeError(w, internalError(err))
		return "iam keys: marshal private"
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		writeError(w, internalError(err))
		return "iam keys: marshal public"
	}
	now := time.Now().UTC()
	rec := saKey{
		ID:        id,
		PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})),
		Algorithm: "KEY_ALG_RSA_2048",
		Created:   now.Format(time.RFC3339),
		Expires:   now.Add(keyLifetime).Format(time.RFC3339),
	}
	if aerr := s.addServiceAccountKey(sa.Email, rec); aerr != nil {
		writeError(w, aerr)
		return "iam keys: " + aerr.Message
	}

	// The key file, which is what a client is really given. `token_uri` is
	// built from the host THIS request arrived on, because it is an
	// instruction to go somewhere rather than an identity -- the rule
	// links.go already states for an object's mediaLink. A key created
	// through localhost therefore carries localhost; code inside a
	// container should use the metadata server instead of a key file.
	file := map[string]any{
		"type":                        "service_account",
		"project_id":                  s.cfg.ProjectID,
		"private_key_id":              id,
		"private_key":                 string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})),
		"client_email":                sa.Email,
		"client_id":                   string(sa.OAuth2ClientID),
		"auth_uri":                    s.requestBase(r) + "/o/oauth2/auth",
		"token_uri":                   s.requestBase(r) + TokenPath,
		"auth_provider_x509_cert_url": s.requestBase(r) + "/oauth2/v1/certs",
		"client_x509_cert_url":        s.requestBase(r) + "/robot/v1/metadata/x509/" + sa.Email,
		"universe_domain":             "googleapis.com",
	}
	body, err := json.Marshal(file)
	if err != nil {
		writeError(w, internalError(err))
		return "iam keys: marshal key file"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"name":            s.serviceAccountName(sa.Email) + "/keys/" + id,
		"privateKeyType":  "TYPE_GOOGLE_CREDENTIALS_FILE",
		"privateKeyData":  base64.StdEncoding.EncodeToString(body),
		"keyAlgorithm":    rec.Algorithm,
		"keyOrigin":       "GOOGLE_PROVIDED",
		"keyType":         "USER_MANAGED",
		"validAfterTime":  rec.Created,
		"validBeforeTime": rec.Expires,
	})
	return ""
}

func (s *Server) listServiceAccountKeys(w http.ResponseWriter, email string) string {
	keys, aerr := s.serviceAccountKeys(email)
	if aerr != nil {
		writeError(w, aerr)
		return "iam keys: " + aerr.Message
	}
	out := make([]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, s.keyDocument(email, k, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": out})
	return ""
}

func (s *Server) getServiceAccountKey(w http.ResponseWriter, email, id string) string {
	keys, aerr := s.serviceAccountKeys(email)
	if aerr != nil {
		writeError(w, aerr)
		return "iam keys: " + aerr.Message
	}
	for _, k := range keys {
		if k.ID == id {
			writeJSON(w, http.StatusOK, s.keyDocument(email, k, true))
			return ""
		}
	}
	writeError(w, notFound("Unknown key %s", id))
	return "iam keys: no such key"
}

func (s *Server) deleteServiceAccountKey(w http.ResponseWriter, email, id string) string {
	aerr := s.updateServiceAccountKeys(email, func(keys []saKey) ([]saKey, *apiError) {
		for i, k := range keys {
			if k.ID == id {
				return append(keys[:i:i], keys[i+1:]...), nil
			}
		}
		return nil, notFound("Unknown key %s", id)
	})
	if aerr != nil {
		writeError(w, aerr)
		return "iam keys: " + aerr.Message
	}
	// An empty object, which is what real GCP answers for a delete here.
	writeJSON(w, http.StatusOK, map[string]any{})
	return ""
}

// keyDocument is the API shape. `publicKeyData` only on a GET, as real
// GCP does -- a listing carries metadata, and never any key material.
func (s *Server) keyDocument(email string, k saKey, withPublic bool) map[string]any {
	doc := map[string]any{
		"name":            s.serviceAccountName(email) + "/keys/" + k.ID,
		"keyAlgorithm":    k.Algorithm,
		"keyOrigin":       "GOOGLE_PROVIDED",
		"keyType":         "USER_MANAGED",
		"validAfterTime":  k.Created,
		"validBeforeTime": k.Expires,
	}
	if withPublic {
		doc["publicKeyData"] = base64.StdEncoding.EncodeToString([]byte(k.PublicKey))
		doc["publicKeyType"] = "TYPE_X509_PEM_FILE"
	}
	return doc
}

// --- storage, on the account itself ---------------------------------------

// keysField is where the keys hang off the stored service account. A
// nimbus-prefixed name because it is not part of Google's own document and
// must not be mistaken for one.
const keysField = "nimbusKeys"

func (s *Server) serviceAccountKeys(email string) ([]saKey, *apiError) {
	res, err := s.store.Get(s.saResourceID(email))
	if err != nil {
		return nil, notFound("Unknown service account %s", email)
	}
	return decodeKeys(res.Body), nil
}

func decodeKeys(body []byte) []saKey {
	var doc struct {
		Keys []saKey `json:"nimbusKeys"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil
	}
	return doc.Keys
}

func (s *Server) addServiceAccountKey(email string, k saKey) *apiError {
	return s.updateServiceAccountKeys(email, func(keys []saKey) ([]saKey, *apiError) {
		return append(keys, k), nil
	})
}

// updateServiceAccountKeys changes the key list under the store's lock.
//
// Through `core.Store.Update` rather than load-mutate-save: two keys
// created concurrently on one account both read the same copy and the
// second write restores the first one's list. That is the lost update this
// project has a rule about, and a typed struct is no excuse for not using
// it -- the map is marshalled inside the closure.
func (s *Server) updateServiceAccountKeys(email string, change func([]saKey) ([]saKey, *apiError)) *apiError {
	var failed *apiError
	err := s.store.Update(s.saResourceID(email), func(body map[string]any) error {
		// `Update` hands over the decoded body and writes it back itself,
		// so the keys are read out of the map rather than re-unmarshalled
		// -- one representation, no chance of the two disagreeing.
		next, aerr := change(keysFromBody(body))
		if aerr != nil {
			failed = aerr
			return nil
		}
		if len(next) == 0 {
			delete(body, keysField)
			return nil
		}
		body[keysField] = next
		return nil
	})
	if failed != nil {
		return failed
	}
	if err != nil {
		return notFound("Unknown service account %s", email)
	}
	return nil
}

// keysFromBody reads the key list back out of a decoded resource body.
// It round-trips through JSON because `Update` hands over `map[string]any`,
// where a stored key is a map and a just-written one is a []saKey.
func keysFromBody(body map[string]any) []saKey {
	raw, ok := body[keysField]
	if !ok {
		return nil
	}
	if keys, ok := raw.([]saKey); ok {
		return keys
	}
	blob, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var keys []saKey
	if json.Unmarshal(blob, &keys) != nil {
		return nil
	}
	return keys
}
