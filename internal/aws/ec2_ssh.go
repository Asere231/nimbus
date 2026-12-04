package aws

import (
	"crypto/ed25519"
	"encoding/json"
	"slices"

	"github.com/Asere231/nimbus/internal/engines/vm"
	"github.com/Asere231/nimbus/internal/sshd"
)

// SSH into an EC2 instance: `ssh -i key.pem ec2-user@127.0.0.1 -p PORT`.
//
// The server is the vm engine's (internal/engines/vm/ssh.go); what is
// AWS's is who may log in. The key is the instance's key pair, copied onto
// the instance at RunInstances -- deleting a key pair in real AWS does not
// touch the instances launched with it, and neither does it here.
//
// The user is the one thing an AMI decides and Nimbus cannot know, because
// an AMI id is opaque here (the provider never even calls DescribeImages).
// So every name AWS's own images use is accepted: ec2-user for Amazon
// Linux, ubuntu, admin for Debian, and root. Sessions run as the
// container's own user whichever is chosen. ec2-user is the one recorded
// for `nimbus ssh --print`.

// ec2SSHUsers are the login names AWS's own images use.
var ec2SSHUsers = []string{"ec2-user", "root", "ubuntu", "admin"}

func (s *Server) sshConfig(host ed25519.PrivateKey) *vm.SSHConfig {
	if host == nil {
		return nil
	}
	return &vm.SSHConfig{HostKey: host, Authorize: s.sshAuthorize, Port: s.sshPort, Record: s.sshRecord}
}

// storedSSH is the part of a stored instance SSH reads. Typed rather
// than read out of a map, so a port written as an int and read back as a
// float64 is the same number.
type storedSSH struct {
	Port int      `json:"nimbusSSHPort"`
	Keys []string `json:"nimbusPublicKeys"`
}

func (s *Server) readStoredSSH(id string) (storedSSH, bool) {
	var f storedSSH
	r, err := s.store.Get(id)
	if err != nil || json.Unmarshal(r.Body, &f) != nil {
		return f, false
	}
	return f, true
}

func (s *Server) sshAuthorize(id, user string, key sshd.PublicKey) bool {
	if !slices.Contains(ec2SSHUsers, user) {
		return false
	}
	f, ok := s.readStoredSSH(id)
	return ok && sshd.AuthorizedBy(f.Keys, key)
}

func (s *Server) sshPort(id string) int {
	f, _ := s.readStoredSSH(id)
	return f.Port
}

func (s *Server) sshRecord(id string, port int) {
	_ = s.store.Update(id, func(body map[string]any) error {
		body["nimbusSSHPort"] = port
		body["nimbusSSHUser"] = ec2SSHUsers[0]
		return nil
	})
}
