// Package sshd is an SSH server, written against the standard library.
package sshd

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
)

// Request is one session's command.
type Request struct {
	User    string
	Command string
	Shell   bool
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

// PublicKey is a client key: its type and its wire blob.
type PublicKey struct {
	Type string
	Blob []byte
}

func (k PublicKey) Equal(o PublicKey) bool { return false }

func ParseAuthorizedKey(line string) (PublicKey, error) {
	return PublicKey{}, errors.New("not implemented")
}

type Config struct {
	HostKey   ed25519.PrivateKey
	Authorize func(user string, key PublicKey) bool
	Run       func(ctx context.Context, r Request) int
}

type Server struct{ ln net.Listener }

func NewServer(cfg Config) *Server { return &Server{} }

func (s *Server) Serve(ln net.Listener) error { s.ln = ln; return errors.New("not implemented") }

func (s *Server) Close() error {
	if s.ln != nil {
		return s.ln.Close()
	}
	return nil
}
