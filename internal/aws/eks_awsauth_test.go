package aws

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// The aws-auth ConfigMap, read and honoured.
//
// A CONFIG_MAP cluster admitted its creator and nobody else, and the
// refusal said why: "because Nimbus does not read the aws-auth
// ConfigMap". That refused MORE than real EKS, not less, so it was a
// stated gap rather than a silent one -- but it made classic EKS, which is
// still the default for a cluster created with no `accessConfig`, usable
// by exactly one principal.
//
// The document is YAML inside a string field, and the main module is
// stdlib-only, so this is a narrow hand parser over the subset the three
// fields really use -- the `hosts.toml` and `registries.yaml` precedent.
// Narrow is the point: anything it cannot read with certainty is REFUSED
// rather than guessed, because a mis-read mapping is an authentication
// decision made on misunderstood text, and admitting the wrong principal
// is the one mistake here that cannot be walked back.

const sampleMapRoles = `
- rolearn: arn:aws:iam::000000000000:role/viewer
  username: viewer-user
  groups:
    - view-only
    - readers
- rolearn: arn:aws:iam::000000000000:role/admin
  username: admin-{{SessionName}}
  groups:
    - system:masters
`

const sampleMapUsers = `
- userarn: arn:aws:iam::000000000000:user/alice
  username: alice
  groups:
    - developers
`

const sampleMapAccounts = `
- "000000000000"
- 111111111111
`

func TestTheAWSAuthParserReadsTheThreeFields(t *testing.T) {
	m, err := parseAWSAuth(sampleMapRoles, sampleMapUsers, sampleMapAccounts)
	if err != nil {
		t.Fatalf("parsing: %v", err)
	}
	if len(m.Roles) != 2 {
		t.Fatalf("got %d roles, want 2: %+v", len(m.Roles), m.Roles)
	}
	if m.Roles[0].ARN != "arn:aws:iam::000000000000:role/viewer" {
		t.Errorf("rolearn = %q", m.Roles[0].ARN)
	}
	if m.Roles[0].Username != "viewer-user" {
		t.Errorf("username = %q", m.Roles[0].Username)
	}
	if strings.Join(m.Roles[0].Groups, ",") != "view-only,readers" {
		t.Errorf("groups = %v, want both in order", m.Roles[0].Groups)
	}
	// The second item must not inherit the first one's groups: a parser
	// that forgets to start a fresh item is the quiet way to grant
	// system:masters to a viewer.
	if strings.Join(m.Roles[1].Groups, ",") != "system:masters" {
		t.Errorf("the second role's groups = %v", m.Roles[1].Groups)
	}
	if len(m.Users) != 1 || m.Users[0].ARN != "arn:aws:iam::000000000000:user/alice" {
		t.Errorf("users = %+v", m.Users)
	}
	// Quoted and unquoted account ids read the same: an account id is
	// digits, which YAML would otherwise take for a number.
	if strings.Join(m.Accounts, ",") != "000000000000,111111111111" {
		t.Errorf("accounts = %v", m.Accounts)
	}
}

// Comments, blank lines and trailing spaces are ordinary in a ConfigMap
// somebody has edited by hand.
func TestTheAWSAuthParserToleratesCommentsAndBlankLines(t *testing.T) {
	m, err := parseAWSAuth(`
# who may read
- rolearn: arn:aws:iam::000000000000:role/viewer   # the reader

  username: viewer
  groups:
    - view-only   # only this
`, "", "")
	if err != nil {
		t.Fatalf("parsing: %v", err)
	}
	if len(m.Roles) != 1 || m.Roles[0].Username != "viewer" ||
		strings.Join(m.Roles[0].Groups, ",") != "view-only" {
		t.Fatalf("got %+v", m.Roles)
	}
}

// An empty or absent field is not an error: a ConfigMap with only
// mapRoles is the common case.
func TestAnAbsentAWSAuthFieldIsNotAnError(t *testing.T) {
	m, err := parseAWSAuth("", "", "")
	if err != nil {
		t.Fatalf("an empty ConfigMap must parse: %v", err)
	}
	if len(m.Roles) != 0 || len(m.Users) != 0 || len(m.Accounts) != 0 {
		t.Errorf("an empty ConfigMap yielded %+v", m)
	}
}

// Anything the parser cannot read with certainty is REFUSED and NAMED.
// Treating an unreadable mapping as empty would admit nobody and read as
// a missing ConfigMap; treating it as a match would admit the wrong
// principal. Both are worse than saying so.
func TestTheAWSAuthParserRefusesWhatItCannotRead(t *testing.T) {
	for name, doc := range map[string]string{
		// A tab cannot be YAML indentation, and guessing its width is how
		// a group list silently attaches to the wrong item.
		"a tab for indentation": "- rolearn: x\n\tusername: y\n",
		// Flow style is legal YAML that this parser does not implement.
		"a flow-style list": "- rolearn: x\n  groups: [a, b]\n",
		// A key with no item to belong to.
		"a key before any item": "rolearn: x\n",
		// A field nobody recognises: silently dropping it is how a
		// `userarn` typed into mapRoles maps nothing and says nothing.
		"an unknown key": "- rolearn: x\n  usernmae: y\n",
		// A line that is neither an item, a key nor a list entry.
		"a bare scalar in a mapping": "- rolearn: x\n  just-a-word\n",
	} {
		if _, err := parseAWSAuth(doc, "", ""); err == nil {
			t.Errorf("%s was accepted: %q", name, doc)
		} else if !strings.Contains(err.Error(), "aws-auth") {
			t.Errorf("%s: the refusal does not name the ConfigMap: %v", name, err)
		}
	}
}

// mapAccounts is a list of bare ids, not a list of mappings -- a different
// shape in the same document, which is why it has its own parse.
func TestMapAccountsRefusesAMappingAndMapRolesRefusesAScalar(t *testing.T) {
	if _, err := parseAWSAuth("", "", "- rolearn: x\n"); err == nil {
		t.Error("mapAccounts accepted a mapping")
	}
	if _, err := parseAWSAuth("- just-an-arn\n", "", ""); err == nil {
		t.Error("mapRoles accepted a bare scalar where a mapping belongs")
	}
}

// What the mapping DECIDES. A role's ARN is matched case-insensitively,
// as ARNs are compared everywhere else here, and the first match wins --
// which is what real aws-iam-authenticator does.
func TestTheMappingDecidesUsernameAndGroups(t *testing.T) {
	m, err := parseAWSAuth(sampleMapRoles, sampleMapUsers, sampleMapAccounts)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		principal string
		username  string
		groups    string
		found     bool
	}{
		{"arn:aws:iam::000000000000:role/viewer", "viewer-user", "view-only,readers", true},
		{"ARN:AWS:IAM::000000000000:ROLE/VIEWER", "viewer-user", "view-only,readers", true},
		{"arn:aws:iam::000000000000:user/alice", "alice", "developers", true},
		// NOT in this account: sampleMapAccounts maps 000000000000, so
		// every principal there is admitted by the account entry. A
		// not-found case has to name an account nobody mapped, or it
		// asserts the opposite of what it means.
		{"arn:aws:iam::222222222222:role/nobody", "", "", false},
	} {
		got, ok := m.lookup(c.principal)
		if ok != c.found {
			t.Errorf("%s: found = %v, want %v", c.principal, ok, c.found)
			continue
		}
		if !ok {
			continue
		}
		if got.Username != c.username || strings.Join(got.Groups, ",") != c.groups {
			t.Errorf("%s -> %q %v", c.principal, got.Username, got.Groups)
		}
	}
}

// An account in mapAccounts admits its principals with no entry of their
// own, which is what the field is for -- and the username is the ARN,
// with no groups, because the ConfigMap says nothing else about them.
func TestAMappedAccountAdmitsItsPrincipalsWithNoGroups(t *testing.T) {
	m, err := parseAWSAuth("", "", sampleMapAccounts)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := m.lookup("arn:aws:iam::000000000000:role/unmapped")
	if !ok {
		t.Fatal("a principal of a mapped account was not admitted")
	}
	if len(got.Groups) != 0 {
		t.Errorf("a mapped account granted groups: %v", got.Groups)
	}
	if _, ok := m.lookup("arn:aws:iam::222222222222:role/elsewhere"); ok {
		t.Error("a principal of an UNmapped account was admitted")
	}
}

// --- the webhook consulting it --------------------------------------------

// stubAWSAuth stands in for the cluster's API server. Nothing in this repo
// tested that path before, so following `serviceAccountAnnotations` as-is
// would have left the CONFIG_MAP decision reachable only with a real k3s
// running -- the `vm.Engine.Reattach` trap, on an authentication decision.
// makeMappedRoles creates the IAM roles the ConfigMap names. An access key
// resolves to a role only once that role EXISTS -- a bare key is the
// account root otherwise, which is unrestricted, so a test that skipped
// this would admit everything and prove nothing.
func makeMappedRoles(t *testing.T, s *Server, names ...string) {
	t.Helper()
	for _, n := range names {
		makeRole(t, s, n, `{"Version":"2012-10-17","Statement":[]}`)
	}
}

func stubAWSAuth(s *Server, mapRoles, mapUsers, mapAccounts string) {
	s.awsAuthReader = func(context.Context, string) (awsAuthMappings, error) {
		return parseAWSAuth(mapRoles, mapUsers, mapAccounts)
	}
}

// A principal named in mapRoles gets in, with the username and groups the
// ConfigMap gives it -- which is the whole point of classic EKS and was
// refused outright before.
func TestAPrincipalInTheAWSAuthConfigMapIsAdmitted(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)
	makeMappedRoles(t, s, "viewer", "admin")
	stubAWSAuth(s, sampleMapRoles, sampleMapUsers, "")

	got := reviewToken(t, s, "c1", eksToken("viewer", time.Now()))
	if !got.Authenticated {
		t.Fatalf("a mapped role was refused: %s", got.Error)
	}
	if got.User.Username != "viewer-user" {
		t.Errorf("username = %q, want the ConfigMap's", got.User.Username)
	}
	if strings.Join(got.User.Groups, ",") != "view-only,readers" {
		t.Errorf("groups = %v, want the ConfigMap's", got.User.Groups)
	}
}

// A principal the ConfigMap does not name is still refused, and the
// refusal must no longer blame Nimbus for not reading the ConfigMap -- it
// read it, and the principal is not in it.
func TestAPrincipalNotInTheConfigMapIsRefused(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)
	makeMappedRoles(t, s, "viewer", "admin", "stranger")
	stubAWSAuth(s, sampleMapRoles, "", "")

	got := reviewToken(t, s, "c1", eksToken("stranger", time.Now()))
	if got.Authenticated {
		t.Fatalf("an unmapped principal was admitted as %q", got.User.Username)
	}
	if strings.Contains(got.Error, "does not read the aws-auth ConfigMap") {
		t.Errorf("the refusal still claims the ConfigMap is unread: %s", got.Error)
	}
	if !strings.Contains(got.Error, "aws-auth") {
		t.Errorf("the refusal does not mention the ConfigMap: %s", got.Error)
	}
}

// The creator still gets in with no ConfigMap at all, which is how a
// cluster is reachable before anybody applies one. This is the behaviour
// that existed before and must not regress.
func TestTheCreatorIsStillAdmittedWithNoConfigMap(t *testing.T) {
	s := newEKSTestServer(t)
	// The role must exist BEFORE the cluster: the creator's ARN is recorded
	// at create from whoever the key resolved to then, so creating the role
	// afterwards records the account root and the test asserts nothing.
	makeMappedRoles(t, s, "owner")
	makeAccessCluster(t, s, "owner", "c1", `{"authenticationMode":"CONFIG_MAP"}`)
	stubAWSAuth(s, "", "", "")

	got := reviewToken(t, s, "c1", eksToken("owner", time.Now()))
	if !got.Authenticated {
		t.Fatalf("the creator was refused: %s", got.Error)
	}
	if strings.Join(got.User.Groups, ",") != "system:masters" {
		t.Errorf("the creator's groups = %v, want system:masters", got.User.Groups)
	}
}

// The ConfigMap's username templates are expanded, reusing the same
// expandUsername the API-mode path already uses -- `{{SessionName}}` in a
// mapRoles username is ordinary in a real cluster.
func TestAConfigMapUsernameTemplateIsExpanded(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)
	makeMappedRoles(t, s, "viewer", "admin", "stranger")
	stubAWSAuth(s, sampleMapRoles, "", "")

	got := reviewToken(t, s, "c1", eksToken("admin", time.Now()))
	if !got.Authenticated {
		t.Fatalf("refused: %s", got.Error)
	}
	if got.User.Username != "admin-admin" {
		t.Errorf("username = %q, want {{SessionName}} expanded to the access key", got.User.Username)
	}
}

// A cluster that cannot be READ must not read as a cluster that mapped
// nobody: an error is refused saying so, where a 404 means "no mappings".
// The empty-result ambiguity, on the authentication path.
func TestAnUnreadableConfigMapIsRefusedDistinctly(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)
	makeMappedRoles(t, s, "viewer")
	s.awsAuthReader = func(context.Context, string) (awsAuthMappings, error) {
		return awsAuthMappings{}, errors.New("cluster is not ready")
	}
	got := reviewToken(t, s, "c1", eksToken("viewer", time.Now()))
	if got.Authenticated {
		t.Fatal("a principal was admitted while the ConfigMap could not be read")
	}
	if !strings.Contains(got.Error, "not ready") {
		t.Errorf("the refusal hides why the ConfigMap could not be read: %s", got.Error)
	}
}

// An API-mode cluster must NOT consult the ConfigMap: in real EKS the
// mode is what decides which mechanism applies, and reading both would
// admit a principal the mode says is not consulted.
func TestAnAPIModeClusterIgnoresTheConfigMap(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "owner", "c1", `{"authenticationMode":"API"}`)
	makeMappedRoles(t, s, "viewer", "admin", "stranger")
	stubAWSAuth(s, sampleMapRoles, "", "")

	got := reviewToken(t, s, "c1", eksToken("viewer", time.Now()))
	if got.Authenticated {
		t.Fatalf("an API-mode cluster admitted a ConfigMap principal as %q", got.User.Username)
	}
	if !strings.Contains(got.Error, "access entry") {
		t.Errorf("an API-mode refusal should be about access entries: %s", got.Error)
	}
}
