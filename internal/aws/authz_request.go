package aws

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
)

// The enforcement point.
//
// One place, in front of every service, rather than a call at the top of
// each handler -- because a handler that forgets to ask is a silent GRANT,
// and a gap that fails open is exactly what this milestone exists to
// remove. The cost is that `route` has to know what action and resource a
// request is about before dispatching it, which is the per-service
// `authzTarget` below.
//
// **An action nobody has mapped is REFUSED**, naming itself. That is the
// uncomfortable choice and it is the right one: the alternative turns
// every gap in the table into a permission nobody granted. It also means a
// gap fails an apply loudly, where it can be seen and fixed, rather than
// quietly passing.
//
// One structural wrinkle: `readParams` (query.go) and `readJSON`
// (restjson.go) CONSUME the request body, so a check that runs before
// dispatch cannot read the body and still leave it for the handler. The
// rule that falls out is clean -- buffer the body for every service except
// S3. Query, DynamoDB and Logs bodies are small and already bounded, while
// S3's can be half a gigabyte and never carries the action anyway: S3 says
// what it wants with the method, the path and the query string.

// authzRequestLimit bounds what is buffered to find a request's target.
// Query bodies are bounded at 8 MB by readParams and JSON ones at 16 MB by
// readJSON, so this is the larger of the two.
const authzRequestLimit = 16 << 20

// target is what a request is asking to do.
type target struct {
	// Action is the IAM action name, e.g. "s3:GetObject".
	Action string
	// Resource is the ARN acted on, or "*" when the request names
	// nothing in particular (listing an account's buckets, say).
	Resource string
	// Others are further resources the SAME action must also be allowed
	// on, for a request that names several -- `TerminateInstances` with
	// two instance ids, or `CreateTags` across a vpc and a subnet. Real
	// AWS requires permission on all of them and refuses the whole call
	// otherwise, rather than doing half of it.
	//
	// Kept apart from Resource rather than making it a slice: Resource is
	// what a refusal names and what a resource policy is looked up by,
	// and every other service names exactly one.
	Others []string
	// Also are DIFFERENT permissions the same request needs, each on its own
	// resource: copying an object is a write to one place and a read of
	// another, and a write allowed alone would read what the caller may not.
	Also []permission
	// Tagging is what the request says about tags on one of those resources,
	// for aws:RequestTag and aws:TagKeys; nil when it says nothing. See
	// authz_tags.go.
	Tagging func(resource string) tagging
}

// sameTags is a Tagging for a request whose tags go to everything it names.
func sameTags(t tagging) func(string) tagging { return func(string) tagging { return t } }

type permission struct{ Action, Resource string }

// authorize decides whether a request may proceed. It returns nil when it
// may, and the service's own refusal when it may not.
//
// The second return value is the note for the activity feed: a denial that
// nobody can see is worse than no enforcement at all, because then an
// apply simply fails.
func (s *Server) authorize(r *http.Request, service string) (*apiError, string) {
	if !s.cfg.EnforceIAM {
		return nil, ""
	}

	c := s.resolveCaller(r, service)

	// An unrestricted principal is allowed before the request is even
	// classified. That is not a shortcut: whether an action is mapped is
	// a question about POLICY, and root has none -- so refusing root for
	// an unmapped action would be refusing it for a reason that cannot
	// apply to it. Found by a test that created an IAM role as root and
	// was refused, which would have made the flag unusable.
	if c.Principal.Unrestricted {
		return nil, ""
	}

	tgt, ok := s.authzTarget(r, service)
	if !ok {
		// Refuse rather than guess. The message names the service and
		// the method so the gap can be closed, the same way an
		// unimplemented action names itself.
		return accessDenied(service, "unknown", c.Principal,
				fmt.Sprintf("Nimbus cannot yet work out which permission %s %s on the %s service needs, "+
					"so with --enforce-iam it is refused rather than allowed", r.Method, r.URL.Path, service)),
			"denied: unmapped " + service + " request " + r.Method + " " + r.URL.Path
	}

	if tgt.Action == alwaysAllowed {
		return nil, ""
	}

	base := s.conditionContext(r, c.Principal)
	if service == "s3" {
		s3ConditionContext(base, r)
	}
	// Each resource has its own tags, so each question has its own context.
	ctx := func(resource string) map[string]string {
		if tgt.Tagging == nil {
			return base
		}
		return withRequestTags(base, tgt.Tagging(resource))
	}

	// The caller's documents AND the resource's own, then the layers that
	// limit both. See authz_layers.go.
	d := s.decide(c, tgt.Action, tgt.Resource, ctx(tgt.Resource))
	if !d.Allowed {
		return accessDenied(service, tgt.Action, c.Principal, d.Reason),
			"denied: " + tgt.Action + " for " + describePrincipal(c.Principal) + " -- " + d.Reason
	}

	// A request naming SEVERAL resources needs permission on every one.
	// Real AWS refuses the whole call rather than acting on the subset it
	// may -- terminating two instances with access to one terminates
	// neither -- so the first refusal decides, and it names the resource
	// that caused it rather than the first in the list.
	var more []permission
	for _, other := range tgt.Others {
		more = append(more, permission{tgt.Action, other})
	}
	for _, p := range append(more, tgt.Also...) {
		if d := s.decide(c, p.Action, p.Resource, ctx(p.Resource)); !d.Allowed {
			return accessDenied(service, p.Action, c.Principal, d.Reason),
				"denied: " + p.Action + " for " + describePrincipal(c.Principal) + " -- " + d.Reason
		}
	}
	return nil, ""
}

func describePrincipal(p authz.Principal) string {
	switch {
	case p.ID == "":
		return "an unidentified caller"
	case p.Kind == "anonymous":
		// Kind and ID are both "anonymous", so the general form reads
		// "anonymous anonymous". There is no identity to name here --
		// that is the whole point of this caller.
		return "an anonymous caller"
	case p.Kind == unmatchedSessionKind:
		return "the temporary access key " + p.ID + " (it matches no role: the role was deleted, " +
			"its trust policy does not allow the service that was given the key, or nobody issued it)"
	}
	return p.Kind + " " + p.ID
}

// accessDenied is the refusal, in the code and the envelope the service's
// own clients recognise.
//
// Getting this wrong is expensive in a way that is easy to miss: a client
// that cannot recognise a denial does not report it, it RETRIES it -- five
// times with backoff for a 5xx. So a refusal is 403, never 500, and it
// carries each service's own code, because the provider matches on the
// code to tell "you may not" from "something is broken".
func accessDenied(service, action string, p authz.Principal, reason string) *apiError {
	message := fmt.Sprintf("%s is not authorized to perform %s: %s",
		describePrincipal(p), action, reason)

	switch service {
	case "ec2":
		// EC2 has its own code, and the aws provider matches on it.
		return &apiError{Status: 403, Code: "UnauthorizedOperation", Message: message}
	case "dynamodb", "lambda", "logs", "eks", "sqs":
		// The JSON services. DynamoDB qualifies its own type name; see
		// writeDynamoError, which does that on the way out.
		return &apiError{Status: 403, Code: "AccessDeniedException", Message: message}
	default:
		// S3, IAM and STS all say AccessDenied.
		return &apiError{Status: 403, Code: "AccessDenied", Message: message}
	}
}

// writeServiceError sends an error in whichever envelope the service's
// clients can read. The three XML shapes go through writeError; the JSON
// services each have their own writer, and DynamoDB's qualifies the
// exception name, which botocore depends on.
func (s *Server) writeServiceError(w http.ResponseWriter, service string, e *apiError) {
	switch service {
	case "dynamodb":
		writeDynamoError(w, e)
	case "logs":
		writeLogsError(w, e)
	case "sqs":
		writeSQSError(w, e)
	case "lambda", "eks":
		writeJSONError(w, e)
	default:
		writeError(w, service, e)
	}
}

// authzTarget works out the action and resource for a request, dispatching
// to whichever service's classifier knows.
func (s *Server) authzTarget(r *http.Request, service string) (target, bool) {
	switch service {
	case "s3":
		return s.s3Target(r)
	case "sts":
		return s.stsTarget(r)
	case "ec2":
		return s.ec2Target(r)
	case "iam":
		return s.iamTarget(r)
	case "dynamodb":
		return s.dynamoTarget(r)
	case "logs":
		return s.logsTarget(r)
	case "sqs":
		return s.sqsTarget(r)
	case "lambda":
		return s.lambdaTarget(r)
	case "eks":
		return s.eksTarget(r)
	}
	return target{}, false
}

// stsTarget covers the two STS actions Nimbus serves.
//
// `sts:GetCallerIdentity` requires NO permissions in real AWS -- it is
// granted to every principal implicitly and cannot be denied by an
// identity policy -- so it is answered without evaluating anything. That
// matters practically: it is how someone checks which identity a tool is
// using, and a setup where you cannot ask "who am I" until you already
// have permissions is one nobody can debug.
func (s *Server) stsTarget(r *http.Request) (target, bool) {
	p, err := readParams(r)
	if err != nil {
		return target{}, false
	}
	switch p.str("Action") {
	case "GetCallerIdentity":
		return target{Action: alwaysAllowed, Resource: "*"}, true
	case "AssumeRole":
		// A request with no RoleArn is malformed, and the handler says so
		// precisely ("Value null at 'roleArn'"). Authorization must not
		// pre-empt that with a denial naming an empty resource: a
		// confusing refusal in place of a clear validation error is a
		// worse answer, so an absent one widens to "*" and lets the
		// handler do its job.
		t := target{Action: "sts:AssumeRole", Resource: p.strOr("RoleArn", "*"), Tagging: sameTags(tagging{Tags: readIAMTags(p)})}
		if passesSessionTags(p) {
			// Passing session tags is a permission of its own.
			t.Also = []permission{{"sts:TagSession", t.Resource}}
		}
		return t, true
	case "AssumeRoleWithWebIdentity":
		// Requires NO permission of the caller, and could not: the caller
		// has no identity until the call succeeds. The role's own trust
		// policy is the whole of the authorization, evaluated in
		// sts_webidentity.go -- so this is `alwaysAllowed` because the
		// decision is made elsewhere, not because nothing decides.
		return target{Action: alwaysAllowed, Resource: "*"}, true
	}
	return target{}, false
}

// alwaysAllowed marks an action that needs no permission at all.
const alwaysAllowed = "(no permission required)"

// deniedReasonHeader carries a refusal's explanation where a body cannot.
// Nimbus's own, not an AWS header: no client reads it, and it exists
// because an HTTP HEAD response has no body to put the reason in. `curl
// -I` shows it, which is the difference between a debuggable refusal and
// "Forbidden: Forbidden".
const deniedReasonHeader = "X-Nimbus-Denied"

// bufferBody reads the request body into memory and returns it, so that
// the authorization check and the handler can both read it.
//
// The caller must put it back with restoreBody AFTER the check, not only
// before: the check's own classifier calls readParams, which reads to EOF,
// so a single reset leaves the handler with an empty body. That cost a
// test -- CreateRole answered "InvalidAction" for a request that plainly
// carried one -- and it is the whole reason this is two functions.
//
// Not done for S3: its bodies are the big ones and it needs no body to
// know what is being asked.
func bufferBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, authzRequestLimit))
	if err != nil {
		return nil, err
	}
	restoreBody(r, body)
	return body, nil
}

func restoreBody(r *http.Request, body []byte) {
	if body != nil {
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
}

// --- explaining ------------------------------------------------------------

// explainActions are the actions worth asking about per resource type.
//
// A TABLE, where Azure and GCP derive theirs -- for the same reason the
// request classifier needed one: AWS's action names do not follow from the
// type. `AWS::S3::Bucket` is acted on by `s3:ListBucket` but its CONTENTS
// by `s3:GetObject` on a different ARN, which no derivation would produce.
//
// A type that is not here gets an empty report rather than invented
// actions, and the inspector says so.
var explainActions = map[string][]string{
	typeBucket:         {"s3:ListBucket", "s3:GetObject", "s3:PutObject", "s3:DeleteBucket"},
	typeDynamoTable:    {"dynamodb:DescribeTable", "dynamodb:GetItem", "dynamodb:PutItem", "dynamodb:DeleteTable"},
	typeVPC:            {"ec2:DescribeVpcs", "ec2:CreateSubnet", "ec2:DeleteVpc"},
	typeLambdaFunction: {"lambda:GetFunction", "lambda:InvokeFunction", "lambda:UpdateFunctionCode", "lambda:DeleteFunction"},
	typeEKSCluster:     {"eks:DescribeCluster", "eks:CreateNodegroup", "eks:DeleteCluster"},
	typeRole:           {"iam:GetRole", "iam:PassRole", "iam:DeleteRole"},
	typeUser:           {"iam:GetUser", "iam:DeleteUser"},
	typePolicy:         {"iam:GetPolicy", "iam:DeletePolicy"},
	typeInstance:       {"ec2:DescribeInstances", "ec2:StopInstances", "ec2:TerminateInstances"},
	typeQueue:          {"sqs:SendMessage", "sqs:ReceiveMessage", "sqs:DeleteMessage", "sqs:DeleteQueue"},
	typeLogGroup:       {"logs:DescribeLogStreams", "logs:PutLogEvents", "logs:DeleteLogGroup"},
}

// resourceARNFor is the ARN those actions are asked about. For S3 the
// object actions are about the bucket's CONTENTS, which is a different ARN
// from the bucket -- the distinction `s3:ListBucket` on the bucket and
// `s3:GetObject` on `bucket/*` exists to draw.
func resourceARNFor(resourceType, action, id string) string {
	if resourceType == typeBucket && strings.Contains(action, "Object") {
		return id + "/*"
	}
	return id
}

// ExplainAccess answers what a principal may do to one resource.
func (s *Server) ExplainAccess(principal, resourceID, resourceType string) authz.Report {
	c := s.callerFor(principal)
	report := authz.Report{
		Principal: c.Principal.ID, Kind: c.Principal.Kind,
		Unrestricted: c.Principal.Unrestricted,
		Enforcing:    s.cfg.EnforceIAM, Resource: resourceID,
	}
	actions := explainActions[resourceType]
	if len(actions) == 0 {
		return report
	}
	for _, action := range actions {
		arn := resourceARNFor(resourceType, action, resourceID)
		// Per action, because the resource differs per action -- a
		// bucket's own ARN for a list, its contents for a read -- and a
		// resource policy is gathered for whichever one is being asked
		// about.
		report.Checks = append(report.Checks, s.explain(c, action, arn))
	}
	return report
}

// ExplainOne answers a single question, which is what `nimbus can` asks.
func (s *Server) ExplainOne(principal, action, resource string) authz.Check {
	return s.explain(s.callerFor(principal), action, resource)
}

// rulesDocs is every document that bears on one request: the caller's own
// and the resource's.
//
// One function, used by the enforcement path AND by both explain paths,
// because the moment they gather different documents the inspector can
// say a thing the server will not do. A fresh slice rather than
// appending to the caller's: `documentsFor` builds its own, so sharing
// the backing array would be harmless today and a lost update later.
func (s *Server) rulesDocs(c caller, resource, versionID string) []policyDocument {
	attached := s.resourcePolicies(resource, versionID, c.Principal)
	if len(attached) == 0 {
		return c.docs
	}
	docs := make([]policyDocument, 0, len(c.docs)+len(attached))
	docs = append(docs, c.docs...)
	return append(docs, attached...)
}

// callerFor resolves a named principal rather than one from a request, so
// the inspector and the CLI can ask about somebody else.
func (s *Server) callerFor(principal string) caller {
	if principal == "" {
		principal = s.cfg.Principal
	}
	if principal == "" {
		return s.rootCaller()
	}
	if c, ok := s.callerForKey(principal); ok {
		return c
	}
	// A name that maps to nothing is reported as itself holding no
	// policies, rather than silently as root: "this principal does not
	// exist" and "this principal may do anything" must not look alike.
	return caller{Principal: authz.Principal{ID: principal, Name: principal, Kind: "unknown"}}
}

// principalTypeOf spells the caller's kind the way IAM does.
//
// AWS's vocabulary is not Nimbus's: a caller that assumed a role is an
// "AssumedRole" to a policy, and the account root is "Account". Mapping
// them here keeps the condition key answering what a real policy expects,
// rather than leaking this codebase's own words into it.
func principalTypeOf(p authz.Principal) string {
	switch p.Kind {
	case "user":
		return "User"
	case "role":
		return "AssumedRole"
	case "root":
		return "Account"
	case "anonymous":
		return "Anonymous"
	}
	return "Unknown"
}

// userIDOf is the unique id a policy sees in aws:userid.
//
// Real AWS mints an opaque id per entity (AIDA... for a user, AROA... for a
// role) and a role SESSION reports "AROA...:session-name". Nimbus derives
// it from the ARN instead, as it derives every other id a client might
// compare between reads -- a value that changed from one request to the
// next would be a condition that passes and then fails for no reason.
// Different from real AWS's, stable and unique here, which is the same
// trade uniqueString() and the key-pair fingerprint already make.
//
// The account root has no userid in the sense a policy means, and nor does
// an unidentified caller, so both are absent rather than invented -- absent
// is a real answer, and Null is the operator that asks about it.
func userIDOf(p authz.Principal) string {
	switch p.Kind {
	case "user":
		return "AIDA" + strings.ToUpper(stableID(p.ID, 17))
	case "role":
		return "AROA" + strings.ToUpper(stableID(p.ID, 17))
	}
	return ""
}

// sourceIP is the address the request came from, with any port removed.
//
// RemoteAddr is "host:port" for TCP, and a policy's aws:SourceIp names a
// host or a CIDR range, so the port has to go. An address Nimbus cannot
// split is passed through unchanged rather than dropped: the condition
// then refuses by naming what it could not read, which is more useful than
// silently having no key at all.
func sourceIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// conditionContext is every condition key Nimbus can answer, built from the
// request in front of it.
//
// It lives in one function so there is exactly one place that decides what
// a policy can see -- and so a test can assert that the SERVER really
// populates these keys. Testing the operators against a context assembled
// by the test itself would pass while nothing built it, which is this
// repo's own "passes for the wrong reason" trap.
//
// A key that does not apply is ABSENT rather than empty. That is not
// tidiness: absent and empty mean different things to IAM, Null is the
// operator that asks which, and an empty aws:username would match a
// StringEquals on "" that a role should never satisfy.
func (s *Server) conditionContext(r *http.Request, p authz.Principal) map[string]string {
	now := time.Now().UTC()
	ctx := map[string]string{
		"aws:PrincipalArn":     p.ID,
		"aws:PrincipalAccount": s.cfg.AccountID,
		"aws:PrincipalType":    principalTypeOf(p),
		"aws:RequestedRegion":  regionOf(r, s.cfg.Region),
		"aws:SourceIp":         sourceIP(r),
		// The truth about the connection, not a convenience. AWS is served
		// over plain HTTP here by design, so the standard hardening policy
		// -- a Deny on aws:SecureTransport false -- really does deny
		// everything, which is what it SAYS.
		"aws:SecureTransport": strconv.FormatBool(r.TLS != nil),
		"aws:CurrentTime":     now.Format(time.RFC3339),
		"aws:EpochTime":       strconv.FormatInt(now.Unix(), 10),
	}
	// aws:username exists only for a user. A StringEquals on it must not
	// match a role, which is what makes the key usable at all.
	if p.Kind == "user" {
		ctx["aws:username"] = p.Name
	}
	// aws:userid is derived from the ARN, as every other id a client might
	// compare between reads is: one that changed from request to request
	// would be a condition that passes and then fails for no reason.
	if id := userIDOf(p); id != "" {
		ctx["aws:userid"] = id
	}
	return ctx
}

// explainContext is the condition context the explainer evaluates against:
// the one a real request to this Nimbus would carry.
//
// There is no *http.Request when answering `nimbus can` or drawing the
// inspector, so one is stood in -- and what it stands for is not a guess.
// Nimbus serves AWS over plain HTTP on this machine, so an explanation is
// about a request that is unencrypted and arrives from loopback. Saying so
// is what keeps the explainer and the enforcement giving the same answer,
// which is the whole reason /api/authz is backed by this code rather than a
// second implementation in JavaScript.
func (s *Server) explainContext(p authz.Principal) map[string]string {
	return s.conditionContext(standInRequest(), p)
}

func standInRequest() *http.Request {
	return &http.Request{
		Method:     http.MethodGet,
		URL:        &url.URL{Path: "/"},
		RemoteAddr: "127.0.0.1:0",
		Header:     http.Header{},
		// TLS stays nil, which is the truth: AWS here is plain HTTP.
	}
}
