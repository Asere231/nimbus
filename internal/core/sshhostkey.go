package core

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// SSHHostKeyFile is the instances' SSH host key, in the certs directory.
const SSHHostKeyFile = "ssh-host-ed25519-key.pem"

// EnsureSSHHostKey loads the ed25519 key every instance's SSH server
// identifies itself with, creating it if it is not there.
//
// One per Nimbus home rather than one per instance: the servers all run on
// this machine's loopback, and a key that is stable across restarts is what
// keeps known_hosts quiet. ed25519 because it is the one host key type
// every current OpenSSH client accepts without configuration.
func EnsureSSHHostKey(dir string) (ed25519.PrivateKey, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, SSHHostKeyFile)
	if key, err := loadSSHHostKey(path); err == nil {
		return key, nil
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generating the SSH host key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(
		&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func loadSSHHostKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("not PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("not an ed25519 key")
	}
	return key, nil
}
