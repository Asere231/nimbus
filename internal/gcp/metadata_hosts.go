package gcp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// The metadata server of a Cloud Run or Cloud Functions container.
//
// Reaching it is the credential, as on an instance (metadata.go), but these
// containers come and go, so instead of a port each they have a NAME each,
// with the account in it and a signature Nimbus alone can make. The container
// is told the name with GCE_METADATA_HOST, and Docker resolves it to this
// machine. It does not end in .localhost, which curl takes for the container
// itself without asking. Nothing is kept, so a restart changes nothing.

const (
	metadataHosts     = ".metadata.nimbus.internal"
	scopeEverything   = "https://www.googleapis.com/auth/cloud-platform"
	defaultRunAccount = DefaultProjectNumber + "-compute@developer.gserviceaccount.com"
)

var hostEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func (s *Server) metadataSign(text string) string {
	mac := hmac.New(sha256.New, s.kmsSecret)
	mac.Write([]byte("metadata host\n" + text))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// metadataName is the name of an account's metadata server for a region. The
// owner is the service or the function whose containers are told it, or "". It is
// in the name as a digest, because a resource's own name can be too long for one.
func (s *Server) metadataName(email, region, owner string) string {
	text := email + "|" + region
	if owner != "" {
		text += "|" + slugOf(owner)
	}
	text = strings.ToLower(hostEncoding.EncodeToString([]byte(text)))
	name := s.metadataSign(text)
	for len(text) > 0 { // a label has 63 characters at the most
		n := min(60, len(text))
		name += "." + text[:n]
		text = text[n:]
	}
	return name + metadataHosts
}

// metadataEnv is what a container is told, and the name Docker has to know.
// An account that is not named is the project's default one, as Cloud Run's
// containers have.
func (s *Server) metadataEnv(email, region, owner string) (env map[string]string, alias string) {
	name := s.metadataName(orDefaultString(email, defaultRunAccount), region, owner)
	host := name
	if _, port, ok := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(s.base(), "http://"), "https://"), ":"); ok {
		host += ":" + port
	}
	return metadataVariables(host), name
}

// withMetadata adds the variables to a container's own, which win.
func withMetadata(env, meta map[string]string) map[string]string {
	for k, v := range meta {
		if _, set := env[k]; !set {
			env[k] = v
		}
	}
	return env
}

// metadataVariables is how Google's libraries are told where their metadata
// server is: GCE_METADATA_HOST, and GCE_METADATA_IP for what the Python one
// asks first, whether there is one at all.
func metadataVariables(host string) map[string]string {
	return map[string]string{"GCE_METADATA_HOST": host, "GCE_METADATA_IP": host}
}

// serveMetadataHost answers for a name metadataName made.
func (s *Server) serveMetadataHost(w http.ResponseWriter, r *http.Request) string {
	mac, encoded, _ := strings.Cut(strings.TrimSuffix(hostOf(r), metadataHosts), ".")
	encoded = strings.ReplaceAll(encoded, ".", "")
	raw, err := hostEncoding.DecodeString(strings.ToUpper(encoded))
	email, region, ok := strings.Cut(string(raw), "|")
	region, owner, _ := strings.Cut(region, "|")
	if err != nil || !ok || !hmac.Equal([]byte(mac), []byte(s.metadataSign(encoded))) {
		writeError(w, notFound("this is not a metadata server"))
		return "metadata: an unknown name"
	}
	serveMetadata(w, r, map[string]string{
		"instance/id":                slugOf(email + region),
		"instance/region":            "projects/" + DefaultProjectNumber + "/regions/" + region,
		"instance/zone":              "projects/" + DefaultProjectNumber + "/zones/" + region + "-1",
		"project/project-id":         s.cfg.ProjectID,
		"project/numeric-project-id": DefaultProjectNumber,
	}, s.accountOf(s.runningWith(owner), email, []string{scopeEverything}))
	return ""
}

// runningWith finds the service or function whose digest is in a name.
func (s *Server) runningWith(digest string) string {
	if digest == "" {
		return ""
	}
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "gcp" && (r.Type == TypeRunService || r.Type == TypeFunction)
	}) {
		if slugOf(r.ID) == digest {
			return r.ID
		}
	}
	return ""
}

// callerResource is the one resource whose metadata server gave out the token a
// request carries, or "". See core.CalledBy.
func (s *Server) callerResource(r *http.Request) string {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	held, _ := s.tokens.get(strings.TrimSpace(token))
	return held.Caller
}

// regionOf is the location in a resource's name.
func regionOf(name string) string {
	_, rest, _ := strings.Cut(name, "/locations/")
	region, _, _ := strings.Cut(rest, "/")
	return region
}
