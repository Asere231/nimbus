package core

import (
	"crypto/tls"
	"errors"
)

// Minter issues server certificates at handshake time, signed by the Nimbus
// CA. Not implemented yet.
type Minter struct{}

// NewMinter loads the CA a Minter signs with.
func NewMinter(c *Certs) (*Minter, error) { return nil, errors.New("not implemented") }

// Mint returns a certificate for a wildcard name.
func (m *Minter) Mint(wildcard string) (*tls.Certificate, error) {
	return nil, errors.New("not implemented")
}
