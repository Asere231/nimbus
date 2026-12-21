package keyvault

import (
	"net/http/httptest"
	"testing"
)

func TestEveryRequestHasTheAccessPolicyPermissionItNeeds(t *testing.T) {
	for _, c := range []struct{ method, path, kind, perm string }{
		{"GET", "/secrets", "secrets", "list"},
		{"GET", "/secrets/x/versions", "secrets", "list"},
		{"GET", "/secrets/x", "secrets", "get"},
		{"GET", "/secrets/x/v1", "secrets", "get"},
		{"PUT", "/secrets/x", "secrets", "set"},
		{"PATCH", "/secrets/x/v1", "secrets", "set"},
		{"DELETE", "/secrets/x", "secrets", "delete"},
		{"POST", "/secrets/x/backup", "secrets", "backup"},
		{"POST", "/secrets/restore", "secrets", "restore"},
		{"GET", "/deletedsecrets", "secrets", "list"},
		{"DELETE", "/deletedsecrets/x", "secrets", "purge"},
		{"POST", "/deletedsecrets/x/recover", "secrets", "recover"},
		{"GET", "/keys", "keys", "list"},
		{"GET", "/keys/x", "keys", "get"},
		{"GET", "/keys/x/versions", "keys", "list"},
		{"POST", "/keys/x/create", "keys", "create"},
		{"PUT", "/keys/x", "keys", "import"},
		{"PATCH", "/keys/x/v", "keys", "update"},
		{"POST", "/keys/x/v/sign", "keys", "sign"},
		{"POST", "/keys/x/v/verify", "keys", "verify"},
		{"POST", "/keys/x/v/encrypt", "keys", "encrypt"},
		{"POST", "/keys/x/v/decrypt", "keys", "decrypt"},
		{"POST", "/keys/x/v/wrapkey", "keys", "wrapKey"},
		{"POST", "/keys/x/v/unwrapkey", "keys", "unwrapKey"},
		{"POST", "/keys/x/rotate", "keys", "rotate"},
		{"GET", "/keys/x/rotationpolicy", "keys", "getrotationpolicy"},
		{"PUT", "/keys/x/rotationpolicy", "keys", "setrotationpolicy"},
		{"DELETE", "/deletedkeys/x", "keys", "purge"},
		{"GET", "/certificates", "certificates", "list"},
		{"GET", "/certificates/c", "certificates", "get"},
		{"POST", "/certificates/c/create", "certificates", "create"},
		{"POST", "/certificates/c/import", "certificates", "import"},
		{"PATCH", "/certificates/c", "certificates", "update"},
		{"DELETE", "/certificates/c", "certificates", "delete"},
		{"PUT", "/certificates/contacts", "certificates", "managecontacts"},
		{"GET", "/certificates/contacts", "", ""},
		{"GET", "/certificates/issuers", "certificates", "listissuers"},
		{"GET", "/certificates/issuers/i", "certificates", "getissuers"},
		{"PUT", "/certificates/issuers/i", "certificates", "setissuers"},
		{"DELETE", "/certificates/issuers/i", "certificates", "deleteissuers"},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		if k, p := PolicyPermission(r, c.path); k != c.kind || p != c.perm {
			t.Errorf("%s %s = %s/%s, want %s/%s", c.method, c.path, k, p, c.kind, c.perm)
		}
	}
}

func TestAPolicyGrantsByNameAllOrManageIssuers(t *testing.T) {
	for _, c := range []struct {
		granted []string
		perm    string
		want    bool
	}{
		{[]string{"Get", "List"}, "get", true},
		{[]string{"get"}, "list", false},
		{[]string{"All"}, "purge", true},
		{[]string{"wrapkey"}, "wrapKey", true},
		{[]string{"ManageIssuers"}, "setissuers", true},
		{[]string{"ManageIssuers"}, "managecontacts", false},
		{nil, "get", false},
	} {
		if got := PolicyAllows(c.granted, c.perm); got != c.want {
			t.Errorf("%v grants %s: %v, want %v", c.granted, c.perm, got, c.want)
		}
	}
}
