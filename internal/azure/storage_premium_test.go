package azure

import "testing"

// The account's kind reaches the data plane, where a premium StorageV2 account
// refuses a block blob and a premium BlockBlobStorage one a page blob.
func TestThePremiumKindReachesTheDataPlane(t *testing.T) {
	srv, s, acct := shareLab(t)
	_, body := do(t, srv, "GET", acct, nil)
	body["sku"] = map[string]any{"name": "Premium_LRS"}
	body["kind"] = "BlockBlobStorage"
	do(t, srv, "PUT", acct, body)
	if got := s.storageAccountSettings("stshares"); !got.Premium || got.Kind != "BlockBlobStorage" {
		t.Errorf("the data plane is told %+v", got)
	}
}
