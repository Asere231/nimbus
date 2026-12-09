package aws

import "fmt"

// Space-delimited filter patterns: `[ip, user, status_code = 404]`.
//
// Not implemented yet. Refused by name rather than matched as a
// substring, which returned nothing and read as "nothing has been
// logged yet".
func parseLogColumnPattern(pattern string) (logMatcher, error) {
	return nil, fmt.Errorf("a space-delimited filter pattern (%s) is not implemented by "+
		"Nimbus; use terms, ?optional terms or -excluded terms", pattern)
}
