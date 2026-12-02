package azure

import (
	"strings"
	"testing"
)

// The storage connection string a function app is handed.
//
// azurerm composes it from the metadata document's storage suffix, which
// CARRIES OUR PORT -- real Azure's never does -- so it arrives as
// `EndpointSuffix=storage.nimbus.localhost:4701`. The .NET storage client
// validates that suffix as a DNS name, refuses the colon, and never
// initialises, which costs a timer trigger its blob lease and a queue
// trigger its queue. Rewriting the ADDRESSING and nothing else is links.go's
// rule: a value is either identity or an instruction to go somewhere, and
// only the second may be fixed.

func TestAPortedEndpointSuffixBecomesExplicitEndpoints(t *testing.T) {
	in := "DefaultEndpointsProtocol=https;AccountName=stjobs;" +
		"AccountKey=c2VjcmV0;EndpointSuffix=storage.nimbus.localhost:4701"
	got := explicitStorageEndpoints(in)

	if strings.Contains(got, "EndpointSuffix") {
		t.Errorf("the suffix survived: %q\nthe .NET client refuses a suffix "+
			"containing a colon, so leaving it is leaving the bug", got)
	}
	for _, want := range []string{
		"BlobEndpoint=https://stjobs.blob.storage.nimbus.localhost:4701/",
		"QueueEndpoint=https://stjobs.queue.storage.nimbus.localhost:4701/",
		"TableEndpoint=https://stjobs.table.storage.nimbus.localhost:4701/",
		"FileEndpoint=https://stjobs.file.storage.nimbus.localhost:4701/",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %q", want, got)
		}
	}
	// The identity half is NOT ours to touch. A rewritten key would be a
	// credential nobody issued, and a rewritten account name would point
	// the host at a different account.
	if !strings.Contains(got, "AccountName=stjobs") {
		t.Errorf("the account name was altered: %q", got)
	}
	if !strings.Contains(got, "AccountKey=c2VjcmV0") {
		t.Errorf("the account key was altered: %q", got)
	}
}

// A suffix with NO port is left alone: it is a name the client can already
// resolve, and rewriting it would change a value for no reason -- the sort
// of helpfulness that makes a later divergence hard to find.
func TestASuffixWithoutAPortIsLeftAlone(t *testing.T) {
	in := "DefaultEndpointsProtocol=https;AccountName=stjobs;" +
		"AccountKey=c2VjcmV0;EndpointSuffix=core.windows.net"
	if got := explicitStorageEndpoints(in); got != in {
		t.Errorf("a portless suffix was rewritten:\n got %q\nwant %q", got, in)
	}
}

// A client that named its endpoints has said where to go, and that
// instruction is not ours to overwrite.
func TestExplicitEndpointsAreNotSecondGuessed(t *testing.T) {
	in := "DefaultEndpointsProtocol=https;AccountName=stjobs;AccountKey=k;" +
		"BlobEndpoint=https://elsewhere.example:9000/;EndpointSuffix=x.y:1"
	if got := explicitStorageEndpoints(in); got != in {
		t.Errorf("an explicit BlobEndpoint was overwritten:\n got %q\nwant %q", got, in)
	}
}

// An ordinary app setting must come through untouched. Every setting is run
// through this, because a trigger names the setting its connection lives in
// -- so a queue trigger's storage may be under any name at all -- which
// means anything that is not a connection string reaches here too.
func TestAnOrdinaryAppSettingIsUntouched(t *testing.T) {
	for _, in := range []string{
		"python",
		"~4",
		"hello world",
		"https://example.test/path?a=b",
		"",
		"a;b;c",
	} {
		if got := explicitStorageEndpoints(in); got != in {
			t.Errorf("an ordinary setting was rewritten:\n got %q\nwant %q", got, in)
		}
	}
}

// And the rewrite reaches a setting under ANY name, through the real
// functionAppEnv rather than the helper -- asserting the helper alone would
// prove the function and not the wiring, which is this repo's signature
// trap.
func TestEveryAppSettingIsRewrittenNotJustAzureWebJobsStorage(t *testing.T) {
	conn := "DefaultEndpointsProtocol=https;AccountName=stjobs;AccountKey=k;" +
		"EndpointSuffix=storage.nimbus.localhost:4701"
	body := map[string]any{"properties": map[string]any{
		"siteConfig": map[string]any{"appSettings": []any{
			map[string]any{"name": "AzureWebJobsStorage", "value": conn},
			map[string]any{"name": "MyQueueStorage", "value": conn},
			map[string]any{"name": "FUNCTIONS_WORKER_RUNTIME", "value": "python"},
		}},
	}}
	env := functionAppEnv(body)
	for _, name := range []string{"AzureWebJobsStorage", "MyQueueStorage"} {
		if strings.Contains(env[name], "EndpointSuffix") {
			t.Errorf("%s was not rewritten: %q\na trigger names the setting its "+
				"connection lives in, so a queue trigger's storage may be under "+
				"any name", name, env[name])
		}
		if !strings.Contains(env[name], "QueueEndpoint=https://stjobs.queue.") {
			t.Errorf("%s has no queue endpoint: %q", name, env[name])
		}
	}
	if env["FUNCTIONS_WORKER_RUNTIME"] != "python" {
		t.Errorf("an ordinary setting was altered: %q", env["FUNCTIONS_WORKER_RUNTIME"])
	}
}
