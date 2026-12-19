// Package k3stest stands in for a k3s cluster, for the tests of every cloud
// that runs one.
package k3stest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// API is a k3s API server's /readyz and GET /api/v1/nodes, over TLS with a
// certificate the engine's API client is handed.
type API struct {
	// Nodes is how many it reports. Below zero, the default, it is the
	// containers running in the Fake: each one is a node.
	Nodes   atomic.Int64
	Port    int
	CA, Key []byte

	t *testing.T
	f *docker.Fake
}

// New starts one, and has f answer the engine's reads of its certificates.
func New(t *testing.T, f *docker.Fake) *API {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake-k3s"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	a := &API{
		CA:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		Key: pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	}
	pair, err := tls.X509KeyPair(a.CA, a.Key)
	if err != nil {
		t.Fatal(err)
	}
	a.t, a.f = t, f
	a.Nodes.Store(-1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(a.serve))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a.Port, _ = strconv.Atoi(port)
	f.Serve(fmt.Sprintf("127.0.0.1:%d", a.Port)) // this server IS the cluster's container
	f.ExecAny = true
	f.ExecOutput["cat "+k3s.AdminCertPath] = a.CA
	f.ExecOutput["cat "+k3s.AdminKeyPath] = a.Key
	f.ExecOutput["cat "+k3s.ServerCAPath] = a.CA
	return a
}

func (a *API) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/readyz":
		fmt.Fprint(w, "ok")
	case "/api/v1/nodes":
		n := a.Nodes.Load()
		if n < 0 {
			n = 0
			for _, c := range a.f.Containers() {
				if c.Running {
					n++
				}
			}
		}
		items := []string{}
		for i := int64(0); i < n; i++ {
			items = append(items, fmt.Sprintf(`{"metadata":{"name":"n%d"}}`, i))
		}
		fmt.Fprintf(w, `{"kind":"NodeList","metadata":{"resourceVersion":"1"},"items":[%s]}`, strings.Join(items, ","))
	default:
		http.NotFound(w, r)
	}
}

// Run puts a cluster's containers in the Fake: its server, on this API's port,
// and the agents numbered.
func (a *API) Run(prefix, id, cluster string, agents ...int) {
	a.t.Helper()
	server := docker.Name(prefix, id, cluster)
	run := func(name, role string, ports map[string]string) {
		if _, err := a.f.Run(context.Background(), docker.RunOptions{Name: name, Image: "k3s", Ports: ports,
			Labels: map[string]string{docker.LabelRole: role, docker.LabelResource: id, docker.LabelCluster: cluster}}); err != nil {
			a.t.Fatal(err)
		}
	}
	run(server, "server", map[string]string{fmt.Sprintf("127.0.0.1:%d", a.Port): "6443"})
	for _, n := range agents {
		run(fmt.Sprintf("%s-agent-%d", server, n), "agent", nil)
	}
}
