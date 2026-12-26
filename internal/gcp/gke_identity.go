package gcp

import (
	"context"
	"errors"
	"log"
	"maps"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Workload Identity Federation for GKE: a pod is somebody in IAM.
//
// A cluster with a workload pool has a metadata server that knows which pod
// asks it, and answers with a token for that pod's Kubernetes service account
// -- or for a Google one, if the Kubernetes account is annotated with it and
// may use it. Nothing in the pod says any of this: it asks 169.254.169.254, as
// on any Google machine, and the engine's routes (internal/engines/k3s,
// routes.go) bring the connection to a port that is this identity's.
//
// Sources, read 2026-12-24: docs.cloud.google.com/kubernetes-engine/docs,
// concepts/workload-identity and how-to/workload-identity.

const (
	impersonateAnnotation = "iam.gke.io/gcp-service-account"
	principalAnnotation   = "iam.gke.io/return-principal-id-as-email"
	metadataNodeLabel     = "iam.gke.io/gke-metadata-server-enabled"
)

// workloadPool is the one pool a project's clusters are in.
func (s *Server) workloadPool() string { return s.cfg.ProjectID + ".svc.id.goog" }

// identityOf is a Kubernetes service account as IAM knows it: by name, by its
// namespace, by its cluster, and by the older name for it.
func (s *Server) identityOf(cluster *core.Resource, namespace, account, uid string) string {
	root := poolRoot + s.workloadPool()
	names := []string{
		"principal:" + root + "/subject/ns/" + namespace + "/sa/" + account,
		"principalSet:" + root + "/*",
		"principalSet:" + root + "/namespace/" + namespace,
		"principalSet:" + root + "/kubernetes.cluster/https://container.googleapis.com/v1/projects/" + s.cfg.ProjectID +
			"/locations/" + cluster.Location + "/clusters/" + cluster.Name,
		"serviceAccount:" + s.workloadPool() + "[" + namespace + "/" + account + "]",
	}
	if uid != "" {
		names = append(names, "principal:"+root+"/kubernetes.serviceaccount.uid/"+uid)
	}
	return strings.Join(names, "\n")
}

// podAccount is the account behind a pod's metadata server.
func (s *Server) podAccount(ctx context.Context, cluster *core.Resource, namespace, account string) (*metadataAccount, *apiError) {
	var ksa struct {
		Metadata struct {
			UID         string            `json:"uid"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	cl := s.k3s.Get(cluster.ID)
	if cl == nil {
		return nil, errorf(http.StatusServiceUnavailable, "backendError", "UNAVAILABLE", "the cluster %s is not running", cluster.Name)
	}
	if err := s.k3s.Call(ctx, cl, http.MethodGet, "/api/v1/namespaces/"+namespace+"/serviceaccounts/"+account, nil, &ksa); err != nil {
		return nil, errorf(http.StatusServiceUnavailable, "backendError", "UNAVAILABLE", "reading the service account %s/%s: %v", namespace, account, err)
	}
	caller := s.identityOf(cluster, namespace, account, ksa.Metadata.UID)
	scopes := []string{scopeEverything}
	email := ksa.Metadata.Annotations[impersonateAnnotation]
	if email == "" {
		out := &metadataAccount{email: s.workloadPool(), scopes: scopes}
		if ksa.Metadata.Annotations[principalAnnotation] == "true" {
			out.email = shownCaller(caller)
		}
		out.token = func() (string, *apiError) {
			return s.mintToken(mintedToken{Member: caller, Scope: scopeEverything, Expires: time.Now().Add(tokenLifetime)}), nil
		}
		out.identity = func(string) (string, *apiError) {
			return "", notFound("the Kubernetes service account %s/%s is not linked to a Google one, which an ID token names: annotate it with %s", namespace, account, impersonateAnnotation)
		}
		return out, nil
	}
	named := s.accountNamed(email, scopes)
	may := func(permission string) *apiError {
		if _, aerr := s.loadServiceAccount(email); aerr != nil {
			return notFound("%s is annotated on %s/%s and there is no such service account", email, namespace, account)
		}
		if !s.cfg.EnforceIAM {
			return nil
		}
		denied, _ := s.decide(caller, permission, email, nil)
		return denied
	}
	return &metadataAccount{email: email, scopes: scopes,
		token: func() (string, *apiError) {
			if aerr := may("iam.serviceAccounts.getAccessToken"); aerr != nil {
				return "", aerr
			}
			return named.token()
		},
		identity: func(audience string) (string, *apiError) {
			if aerr := may("iam.serviceAccounts.getOpenIdToken"); aerr != nil {
				return "", aerr
			}
			return named.identity(audience)
		}}, nil
}

// podMetadata serves one Kubernetes service account's pods.
func (s *Server) podMetadata(clusterID, namespace, account string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cluster, err := s.store.Get(clusterID)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		body := bodyOf(cluster)
		var who *metadataAccount
		if strings.HasPrefix(r.URL.Path, "/computeMetadata/v1/"+saMetadataPrefix) {
			var aerr *apiError
			if who, aerr = s.podAccount(r.Context(), cluster, namespace, account); aerr != nil {
				w.Header().Set("Metadata-Flavor", "Google")
				http.Error(w, aerr.Message, aerr.Status)
				return
			}
		}
		serveMetadata(w, r, map[string]string{
			"instance/id":                          string(numericID(clusterID)),
			"instance/hostname":                    "gke-" + cluster.Name,
			"instance/zone":                        "projects/" + DefaultProjectNumber + "/zones/" + cluster.Location,
			"instance/attributes/cluster-name":     cluster.Name,
			"instance/attributes/cluster-location": cluster.Location,
			"instance/attributes/cluster-uid":      str(body["id"]),
			"project/project-id":                   s.cfg.ProjectID,
			"project/numeric-project-id":           DefaultProjectNumber,
		}, who)
	})
}

// podIdentities is the listeners behind the routes: one for each service
// account that has a pod.
type podIdentities struct {
	mu      sync.Mutex
	servers map[string]*http.Server // by cluster, namespace and account
	ports   map[string]int
	told    map[string]string // the nodes a cluster had when its DNS and they were told
	routed  map[string]bool   // clusters with routes
}

// port is where an identity is served, from now on.
func (p *podIdentities) port(key string, h http.Handler) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if at, ok := p.ports[key]; ok {
		return at, nil
	}
	// Every address, because a node reaches this machine by its bridge.
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		return 0, err
	}
	srv := &http.Server{Handler: core.OnlyHosts(h), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	p.servers[key], p.ports[key] = srv, ln.Addr().(*net.TCPAddr).Port
	return p.ports[key], nil
}

// keep closes every listener whose key is not wanted.
func (p *podIdentities) keep(wanted map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, srv := range p.servers {
		if !wanted[key] {
			_ = srv.Close()
			delete(p.servers, key)
			delete(p.ports, key)
		}
	}
}

// forget drops what is known about clusters that are gone: the next one of the
// same name has been told nothing.
func (p *podIdentities) forget(here map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	gone := func(id string) bool { return !here[id] }
	maps.DeleteFunc(p.told, func(id, _ string) bool { return gone(id) })
	maps.DeleteFunc(p.routed, func(id string, _ bool) bool { return gone(id) })
}

// want adds every key there is that begins like this.
func (p *podIdentities) want(wanted map[string]bool, prefix string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key := range p.servers {
		if strings.HasPrefix(key, prefix) {
			wanted[key] = true
		}
	}
}

// usesWorkloadIdentity is whether a cluster's pods are to be caught. Its
// pools share their nodes here, so it is all of them unless every pool says
// otherwise.
func usesWorkloadIdentity(body map[string]any) bool {
	if str(mapOf(body["workloadIdentityConfig"])["workloadPool"]) == "" || str(body["status"]) != "RUNNING" {
		return false
	}
	pools, _ := body["nodePools"].([]any)
	for _, p := range pools {
		if str(mapOf(mapOf(mapOf(p)["config"])["workloadMetadataConfig"])["mode"]) != "GCE_METADATA" {
			return true
		}
	}
	return len(pools) == 0
}

// errNotNow is a cluster whose nodes are changing.
var errNotNow = errors.New("the cluster's nodes are changing")

// syncIdentities has every cluster route its pods as they are now.
func (s *Server) syncIdentities(ctx context.Context) {
	wanted, here := map[string]bool{}, map[string]bool{}
	ids := s.identities
	for _, cluster := range s.store.List(func(r *core.Resource) bool { return r.Type == TypeGKECluster }) {
		using := !cluster.Deleting && usesWorkloadIdentity(bodyOf(cluster))
		ids.mu.Lock()
		routed := ids.routed[cluster.ID]
		ids.mu.Unlock()
		if s.k3s.Get(cluster.ID) == nil {
			continue
		}
		here[cluster.ID] = true
		if !using && !routed {
			continue
		}
		var err error
		if using {
			err = s.routePods(ctx, cluster, wanted)
		} else {
			err = s.k3s.RouteMetadata(ctx, cluster.ID, nil)
		}
		if err != nil {
			ids.want(wanted, cluster.ID+"|") // its routes are as they were
		}
		if err != nil && !errors.Is(err, errNotNow) && ctx.Err() == nil && s.k3s.Get(cluster.ID) != nil {
			log.Printf("nimbus: the metadata server of cluster %s: %v", cluster.Name, err)
		}
		if err == nil {
			ids.mu.Lock()
			ids.routed[cluster.ID] = using
			ids.mu.Unlock()
		}
	}
	ids.keep(wanted)
	ids.forget(here)
}

func (s *Server) routePods(ctx context.Context, cluster *core.Resource, wanted map[string]bool) error {
	ids := s.identities
	nodes := strings.Join(s.k3s.NodeContainers(cluster.ID), " ")
	if nodes == "" {
		// A node may be replaced by one of the same name, which has to be
		// told again.
		ids.mu.Lock()
		delete(ids.told, cluster.ID)
		ids.mu.Unlock()
		return errNotNow
	}
	pods, err := s.k3s.PodIdentities(ctx, cluster.ID)
	if err != nil {
		return err
	}
	byPod := map[string]int{}
	for _, pod := range pods {
		key := strings.Join([]string{cluster.ID, pod.Namespace, pod.ServiceAccount}, "|")
		port, err := ids.port(key, s.podMetadata(cluster.ID, pod.Namespace, pod.ServiceAccount))
		if err != nil {
			return err
		}
		byPod[pod.IP], wanted[key] = port, true
	}
	if err := s.k3s.RouteMetadata(ctx, cluster.ID, byPod); err != nil {
		return err
	}
	ids.mu.Lock()
	told := ids.told[cluster.ID]
	ids.mu.Unlock()
	if told == nodes {
		return nil
	}
	if err := s.k3s.NameMetadata(ctx, cluster.ID, "metadata.google.internal", "metadata.goog"); err != nil {
		return err
	}
	if err := s.k3s.LabelNodes(ctx, cluster.ID, metadataNodeLabel, "true"); err != nil {
		return err
	}
	ids.mu.Lock()
	ids.told[cluster.ID] = nodes
	ids.mu.Unlock()
	return nil
}

// watchIdentities keeps the routes until ctx ends. A pod's address is known
// about when its containers start, so it is asked for often.
func (s *Server) watchIdentities(ctx context.Context) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		s.syncIdentities(ctx)
		select {
		case <-ctx.Done():
			s.identities.keep(nil)
			return
		case <-t.C:
		}
	}
}

func newPodIdentities() *podIdentities {
	return &podIdentities{servers: map[string]*http.Server{}, ports: map[string]int{}, told: map[string]string{}, routed: map[string]bool{}}
}
