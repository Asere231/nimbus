package main

import "testing"

// az joins a path straight onto the Resource Manager endpoint when it follows
// a web app's deployment.
func TestAzIsGivenAResourceManagerEndpointWithASlash(t *testing.T) {
	args := azRegisterArgs("nimbus", "https://localhost:4701", "", "")
	for i, a := range args {
		if a == "--endpoint-resource-manager" {
			if args[i+1] != "https://localhost:4701/" {
				t.Errorf("registered %s", args[i+1])
			}
			return
		}
	}
	t.Error("no Resource Manager endpoint")
}
