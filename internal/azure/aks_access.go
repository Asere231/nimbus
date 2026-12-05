package azure

// STUB: AKS in-cluster authorization. Replaced by the implementation in
// the next commit; it exists so the tests compile and fail for the right
// reason.

const (
	aksWebhookPrefix         = "/_nimbus/aks/"
	aksWebhookDirInContainer = "/etc/rancher/k3s/nimbus-aks-webhooks"
	aksServerID              = "6dae42f8-4368-4678-94ff-3960e28e3630"
)

func aksWebhookStem(clusterID string) string            { return "" }
func aksWebhookFiles(stem string) (authn, authz string) { return "", "" }
func containerReachableURL(u string) string             { return u }

type sarResource struct {
	Namespace   string `json:"namespace"`
	Verb        string `json:"verb"`
	Group       string `json:"group"`
	Resource    string `json:"resource"`
	Subresource string `json:"subresource"`
	Name        string `json:"name"`
}

func aksDataAction(a *sarResource) (string, bool)   { return "", false }
func aksNonResourceAction(path, verb string) string { return "" }
