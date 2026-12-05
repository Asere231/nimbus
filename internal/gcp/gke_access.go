package gcp

// GKE in-cluster authorization. A stub, so the tests compile and fail for
// the right reason; the implementation follows.

const gkeWebhookPrefix = "/_nimbus/gke/"

const gkeWebhookDirInContainer = "/etc/rancher/k3s/nimbus-gke-webhooks"

func gkeWebhookFiles(location, cluster string) (authn, authz string) {
	stem := location + "-" + cluster
	return stem + "-token-review.yaml", stem + "-authorize.yaml"
}

type gkeSARResource struct {
	Namespace   string `json:"namespace"`
	Verb        string `json:"verb"`
	Group       string `json:"group"`
	Resource    string `json:"resource"`
	Subresource string `json:"subresource"`
	Name        string `json:"name"`
}
