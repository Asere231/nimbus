package gcp

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/engines/vm"
)

// The GCE metadata server, as far as a container can reach it.
//
// Real GCE metadata is metadata.google.internal, which resolves to
// 169.254.169.254 -- a link-local address a container cannot reach without
// a route only root can add. So Nimbus serves each instance's metadata on
// its own ordinary port and tells the container where it is with
// GCE_METADATA_HOST, which Google's own client libraries read.
//
// That variable is host:port with NO SCHEME, where AWS's
// AWS_EC2_METADATA_SERVICE_ENDPOINT is a full URL. Same idea, different
// spelling, which is why the vm engine hands the plugin both forms and lets
// it choose rather than deciding for it.
//
// It mints access tokens at .../service-accounts/default/token since
// Milestone 26 -- this comment said for fifteen milestones that it did
// not, and that "there is no OAuth here at all", which was a to-do
// written as a limitation. That endpoint is how code INSIDE Nimbus
// authenticates with no key file: the credential is network position, as
// it is in real GCE, because reaching this port IS being this instance.
//
// The one thing real GCE does that this still does not: it answers only
// to requests carrying `Metadata-Flavor: Google`. Nimbus does not insist,
// because refusing a request over a header nobody can see is a debugging
// session nobody needs -- but it SENDS the header on every answer, which
// is the half clients check.

// instanceMetadata builds the handler for one instance's metadata.
//
// The paths are GCE's: /computeMetadata/v1/... with a directory listing for
// anything ending in "/". Values are plain text; ?recursive=true answers
// JSON, which is what the client libraries actually ask for.
func (s *Server) instanceMetadata(link string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := s.store.Get(link)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil {
			http.NotFound(w, r)
			return
		}

		serveMetadata(w, r, s.metadataDocument(body), s.instanceAccount(link, body))
	})
}

// metadataDocument is the flat path -> value map an instance can read.
func (s *Server) metadataDocument(body map[string]any) map[string]string {
	zone := lastSegment(str(body["zone"]))
	doc := map[string]string{
		"instance/id":                str(body["id"]),
		"instance/name":              str(body["name"]),
		"instance/hostname":          str(body["name"]) + "." + zone + ".c." + s.cfg.ProjectID + ".internal",
		"instance/zone":              "projects/" + s.cfg.ProjectID + "/zones/" + zone,
		"instance/machine-type":      "projects/" + s.cfg.ProjectID + "/zones/" + zone + "/machineTypes/" + lastSegment(str(body["machineType"])),
		"instance/cpu-platform":      str(body["cpuPlatform"]),
		"project/project-id":         s.cfg.ProjectID,
		"project/numeric-project-id": DefaultProjectNumber,
	}
	if nics, ok := body["networkInterfaces"].([]any); ok && len(nics) > 0 {
		if nic, ok := nics[0].(map[string]any); ok {
			doc["instance/network-interfaces/0/ip"] = str(nic["networkIP"])
			doc["instance/network-interfaces/0/subnetmask"] = "255.255.255.0"
		}
	}
	// Whatever the instance was given, under instance/attributes -- which
	// is where a startup script lives, and where anything custom goes.
	if meta, ok := body["metadata"].(map[string]any); ok {
		if items, ok := meta["items"].([]any); ok {
			for _, it := range items {
				if item, ok := it.(map[string]any); ok {
					if k := str(item["key"]); k != "" {
						doc["instance/attributes/"+k] = str(item["value"])
					}
				}
			}
		}
	}
	return doc
}

// metadataLookup answers one path, or lists the keys below it.
func metadataLookup(doc map[string]string, path string) (string, bool) {
	if v, ok := doc[path]; ok {
		return v, true
	}
	if path != "" && !strings.HasSuffix(path, "/") {
		return "", false
	}
	var keys []string
	seen := map[string]bool{}
	for k := range doc {
		if !strings.HasPrefix(k, path) {
			continue
		}
		rest := strings.TrimPrefix(k, path)
		if cut := strings.Index(rest, "/"); cut >= 0 {
			rest = rest[:cut+1]
		}
		if rest != "" && !seen[rest] {
			seen[rest] = true
			keys = append(keys, rest)
		}
	}
	if len(keys) == 0 {
		return "", false
	}
	sortStrings(keys)
	return strings.Join(keys, "\n"), true
}

func sortStrings(in []string) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j] < in[j-1]; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

// nestMetadata turns the flat path -> value map into the nested object
// real GCE answers a recursive query with, rooted at prefix.
func nestMetadata(doc map[string]string, prefix string) map[string]any {
	out := map[string]any{}
	for path, value := range doc {
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		segments := strings.Split(strings.TrimPrefix(path, prefix), "/")
		node := out
		for i, seg := range segments {
			if seg == "" {
				continue
			}
			if i == len(segments)-1 {
				node[seg] = value
				break
			}
			child, ok := node[seg].(map[string]any)
			if !ok {
				child = map[string]any{}
				node[seg] = child
			}
			node = child
		}
	}
	return out
}

// --- service accounts, and the tokens they mint ---------------------------

// saMetadataPrefix is where an instance's service accounts live.
const saMetadataPrefix = "instance/service-accounts/"

// instanceServiceAccount reads the account an instance carries.
//
// The google provider sends `serviceAccounts` as an ARRAY, because an
// instance may in principle have several, and `default` is an alias for
// the first. An instance with none has NO account -- real GCE 404s these
// paths then, and inventing one would hand out a credential the
// configuration never asked for.
func instanceServiceAccount(body map[string]any) (email string, scopes []string, ok bool) {
	accounts, _ := body["serviceAccounts"].([]any)
	if len(accounts) == 0 {
		return "", nil, false
	}
	first, _ := accounts[0].(map[string]any)
	email = str(first["email"])
	if email == "" {
		return "", nil, false
	}
	if raw, isList := first["scopes"].([]any); isList {
		for _, sc := range raw {
			if v := str(sc); v != "" {
				scopes = append(scopes, v)
			}
		}
	}
	return email, scopes, true
}

// metadataAccount is the service account behind a metadata server: an
// instance's, a container's or a pod's. Nil is none.
type metadataAccount struct {
	email  string
	scopes []string
	// token and identity mint for it, or say why not.
	token    func() (string, *apiError)
	identity func(audience string) (string, *apiError)
}

// accountNamed is an account whose metadata server may mint for it: where one
// is reachable from is the credential.
func (s *Server) accountNamed(email string, scopes []string) *metadataAccount {
	return s.accountOf("", email, scopes)
}

// accountOf is the same for a metadata server that one resource alone reaches,
// so that a token from it says who is calling.
func (s *Server) accountOf(caller, email string, scopes []string) *metadataAccount {
	return &metadataAccount{email: email, scopes: scopes,
		token: func() (string, *apiError) {
			return s.mintToken(mintedToken{Member: "serviceAccount:" + email, Scope: strings.Join(scopes, " "), Expires: time.Now().Add(tokenLifetime), Caller: caller}), nil
		},
		identity: func(audience string) (string, *apiError) {
			if token := s.mintIDToken(email, audience); token != "" {
				return token, nil
			}
			return "", notFound("Nimbus has no ID-token signing key")
		}}
}

func (s *Server) instanceAccount(link string, body map[string]any) *metadataAccount {
	email, scopes, ok := instanceServiceAccount(body)
	if !ok {
		return nil
	}
	return s.accountOf(link, email, scopes)
}

// serve answers everything under instance/service-accounts/.
func (a *metadataAccount) serve(w http.ResponseWriter, r *http.Request, rest string) {
	if a == nil {
		http.NotFound(w, r)
		return
	}
	say := func(text string) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, text)
	}
	refuse := func(e *apiError) { http.Error(w, e.Message, e.Status) }

	// The listing: the alias and the email, each a directory.
	if rest == "" {
		say("default/\n" + a.email + "/\n")
		return
	}

	// `default` is an alias for the account; so is its own email, which is
	// what a client reading the listing above and following a name uses.
	account, field, _ := strings.Cut(rest, "/")
	if account != "default" && account != a.email {
		http.NotFound(w, r)
		return
	}

	switch field {
	case "":
		if r.URL.Query().Get("recursive") == "true" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"aliases": []string{"default"}, "email": a.email, "scopes": a.scopes})
			return
		}
		say("aliases\nemail\nidentity\nscopes\ntoken\n")
	case "email":
		say(a.email)
	case "aliases":
		say("default")
	case "scopes":
		// NEWLINE-separated plain text, not JSON: a client splits on
		// lines, and a JSON array would read as one very long scope.
		say(strings.Join(a.scopes, "\n") + "\n")
	case "token":
		// The only metadata value that is a JSON document. Minted here
		// and now, so its hour starts when it is asked for.
		token, aerr := a.token()
		if aerr != nil {
			refuse(aerr)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": token,
			"expires_in":   int(tokenLifetime.Seconds()),
			"token_type":   "Bearer",
		})
	case "identity":
		// The audience is REQUIRED, as real GCE requires it. Defaulting
		// it would issue a token for an audience nobody asked for, which
		// is the one thing an audience exists to prevent.
		audience := r.URL.Query().Get("audience")
		if audience == "" {
			http.Error(w, "non-empty audience parameter required", http.StatusBadRequest)
			return
		}
		token, aerr := a.identity(audience)
		if aerr != nil {
			refuse(aerr)
			return
		}
		say(token)
	default:
		http.NotFound(w, r)
	}
}

// serveMetadata answers a metadata request from a flat document and an
// account.
func serveMetadata(w http.ResponseWriter, r *http.Request, doc map[string]string, account *metadataAccount) {
	w.Header().Set("Metadata-Flavor", "Google")
	path, ok := strings.CutPrefix(r.URL.Path, "/computeMetadata/v1/")
	if r.URL.Path == "/computeMetadata/v1" {
		path, ok = "", true
	}
	if !ok {
		if r.URL.Path != "/" { // which a client asks to find out whether this is one
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "computeMetadata/\n")
		return
	}
	// Service accounts are answered BEFORE the flat document, and are not
	// part of it. A token has to be MINTED, so it cannot be a value in a map
	// built on every read: a recursive dump would hand out tokens nobody
	// asked for, and put a live credential in a blob a client logs. And
	// `identity` takes a query parameter.
	if rest, ok := strings.CutPrefix(path, saMetadataPrefix); ok {
		account.serve(w, r, rest)
		return
	}
	// ?recursive=true answers JSON, and real GCE NESTS it: the path segments
	// are object keys. A client walking instance.attributes["startup-script"]
	// finds nothing in the flat shape, and nothing says why.
	if r.URL.Query().Get("recursive") == "true" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(nestMetadata(doc, path))
		return
	}
	value, ok := metadataLookup(doc, path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, value)
}

// Keeping an instance's metadata port across a restart.
//
// The address is baked into the container's environment when the container
// starts (GCE_METADATA_HOST), so the only listener that is any use to a
// container that already exists is one on the port it was already told
// about. Recorded the way nimbusSSHPort is; see vm.MetadataConfig and
// internal/engines/vm/reattach.go.
func (s *Server) metadataConfig() *vm.MetadataConfig {
	return &vm.MetadataConfig{
		Handler: func(link string) http.Handler { return s.instanceMetadata(link) },
		Port:    s.metadataPort,
		Record:  s.recordMetadataPort,
	}
}

func (s *Server) metadataPort(link string) int {
	var f struct {
		Port int `json:"nimbusMetadataPort"`
	}
	if r, err := s.store.Get(link); err == nil {
		_ = json.Unmarshal(r.Body, &f)
	}
	return f.Port
}

func (s *Server) recordMetadataPort(link string, port int) {
	_ = s.store.Update(link, func(body map[string]any) error {
		body["nimbusMetadataPort"] = port
		return nil
	})
}
