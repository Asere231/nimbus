package azure

import (
	"crypto/ed25519"
	"encoding/json"

	"github.com/Asere231/nimbus/internal/engines/vm"
	"github.com/Asere231/nimbus/internal/sshd"
)

// SSH into an Azure VM: `ssh -i key adminuser@127.0.0.1 -p PORT`.
//
// The server is the vm engine's; what is Azure's is who may log in, and a
// VM says so exactly: osProfile.adminUsername is the user and
// linuxConfiguration.ssh.publicKeys the keys (azurerm's admin_ssh_key).
// Both are read from the stored VM at every login, so an update that
// replaces a key takes effect at once.

func (s *Server) sshConfig(host ed25519.PrivateKey) *vm.SSHConfig {
	if host == nil {
		return nil
	}
	return &vm.SSHConfig{HostKey: host, Authorize: s.sshAuthorize, Port: s.sshPort, Record: s.sshRecord}
}

func (s *Server) storedVM(id string) map[string]any {
	r, err := s.store.Get(id)
	if err != nil {
		return nil
	}
	var body map[string]any
	if json.Unmarshal(r.Body, &body) != nil {
		return nil
	}
	return body
}

func (s *Server) sshAuthorize(id, user string, key sshd.PublicKey) bool {
	body := s.storedVM(id)
	osProfile := objAt(body, "properties", "osProfile")
	admin := str(osProfile["adminUsername"])
	return admin != "" && user == admin && sshd.AuthorizedBy(vmPublicKeys(osProfile), key)
}

func (s *Server) sshPort(id string) int {
	var f struct {
		Port int `json:"nimbusSSHPort"`
	}
	if r, err := s.store.Get(id); err == nil {
		_ = json.Unmarshal(r.Body, &f)
	}
	return f.Port
}

func (s *Server) sshRecord(id string, port int) {
	_ = s.store.Update(id, func(body map[string]any) error {
		body["nimbusSSHPort"] = port
		body["nimbusSSHUser"] = str(objAt(body, "properties", "osProfile")["adminUsername"])
		return nil
	})
}
