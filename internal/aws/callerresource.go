package aws

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Which resource made a call, where its session token proves it.
//
// The access key does not: it is the role's, and ten functions may share one.
// The token's first part is made from the role AND the session's name, so it
// can be compared with the one each function or instance of the account was
// given. Two forms count, and nobody can ask for either:
//
//   - a Lambda's, the only token with no deadline in it
//   - an instance's, whose session name has a character that sts:AssumeRole
//     does not allow in a RoleSessionName ([\w+=,.@-]*)
//
// A person's session, a pod's (its token names a service account, which many
// pods may have) and a plain access key are nobody's in the record.

// instanceSession is the session name of an instance's own credentials.
func instanceSession(id string) string { return "ec2/" + id }

func (s *Server) callerResource(r *http.Request) string {
	token, ours := strings.CutPrefix(sessionTokenOf(r), sessionTokenPrefix)
	if !ours {
		return ""
	}
	parts := strings.Split(token, ".")
	if len(parts) == 1 {
		for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == typeLambdaFunction }) {
			var fn struct{ Role, FunctionName string }
			if json.Unmarshal(res.Body, &fn) == nil && sessionTokenWithoutDeadline(fn.Role, fn.FunctionName) == sessionTokenPrefix+token {
				return res.ID
			}
		}
		return ""
	}
	if len(parts) < 3 || !s.sessionMACMatches(parts) {
		return ""
	}
	key := accessKeyOf(r)
	for _, role := range s.store.List(func(r *core.Resource) bool { return r.Type == typeRole }) {
		if sessionKeyFor(role.ID) != key {
			continue
		}
		for _, i := range s.store.List(func(r *core.Resource) bool { return r.Type == typeInstance }) {
			if stableID(role.ID+"/"+instanceSession(i.ID), 32) == parts[0] {
				return i.ID
			}
		}
	}
	return ""
}

// reached names the table, queue or log group that a JSON call was for.
// Those calls all post to "/", so the path says nothing.
func (s *Server) reached(r *http.Request, id string) {
	if _, err := s.store.Get(id); err == nil {
		core.Reached(r, id)
	}
}

// reachedTable is the one table a DynamoDB call names. A batch over several
// names none of them.
func (s *Server) reachedTable(r *http.Request, req map[string]any) {
	name := str(req["TableName"])
	if items, ok := req["RequestItems"].(map[string]any); ok && len(items) == 1 {
		for name = range items {
		}
	}
	if name == "" {
		return
	}
	if !strings.HasPrefix(name, "arn:") {
		name = s.dynamoTableARN(name)
	}
	s.reached(r, name)
}
