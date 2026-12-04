package gcp

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"

	"github.com/Asere231/nimbus/internal/engines/vm"
	"github.com/Asere231/nimbus/internal/sshd"
)

// SSH into a GCE instance: `ssh -i key user@127.0.0.1 -p PORT`.
//
// The server is the vm engine's; what is GCP's is who may log in. The
// instance's ssh-keys metadata is "user:key" per line, so unlike EC2 each
// key names its user, and a key logs in as that user and no other. Read
// from the stored instance at every login. Project-wide keys
// (commonInstanceMetadata) are not modelled.

func (s *Server) sshConfig(host ed25519.PrivateKey) *vm.SSHConfig {
	if host == nil {
		return nil
	}
	return &vm.SSHConfig{HostKey: host, Authorize: s.sshAuthorize, Port: s.sshPort, Record: s.sshRecord}
}

// gceSSHKey is one line of ssh-keys.
type gceSSHKey struct{ user, key string }

func gceSSHKeys(body map[string]any) []gceSSHKey {
	var out []gceSSHKey
	for _, line := range strings.Split(metadataValue(body, "ssh-keys"), "\n") {
		if user, key, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && user != "" && key != "" {
			out = append(out, gceSSHKey{user, key})
		}
	}
	return out
}

func (s *Server) storedInstance(link string) map[string]any {
	r, err := s.store.Get(link)
	if err != nil {
		return nil
	}
	var body map[string]any
	if json.Unmarshal(r.Body, &body) != nil {
		return nil
	}
	return body
}

func (s *Server) sshAuthorize(link, user string, key sshd.PublicKey) bool {
	var mine []string
	for _, k := range gceSSHKeys(s.storedInstance(link)) {
		if k.user == user {
			mine = append(mine, k.key)
		}
	}
	return sshd.AuthorizedBy(mine, key)
}

func (s *Server) sshPort(link string) int {
	var f struct {
		Port int `json:"nimbusSSHPort"`
	}
	if r, err := s.store.Get(link); err == nil {
		_ = json.Unmarshal(r.Body, &f)
	}
	return f.Port
}

func (s *Server) sshRecord(link string, port int) {
	_ = s.store.Update(link, func(body map[string]any) error {
		body["nimbusSSHPort"] = port
		if keys := gceSSHKeys(body); len(keys) > 0 {
			body["nimbusSSHUser"] = keys[0].user
		}
		return nil
	})
}
