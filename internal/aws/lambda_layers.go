package aws

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/funcs"
)

// Lambda layers: a zip the runtime already knows where to look for.
//
// A layer is extracted into /opt, and that is the whole mechanism --
// measured against public.ecr.aws/lambda/python:3.12, whose handler sees
// a `sys.path` beginning `/var/task`,
// `/opt/python/lib/python3.12/site-packages`, `/opt/python`. So the AWS
// base image already implements the layer contract, exactly as it already
// contains the Runtime Interface Emulator, and Nimbus's whole job is to
// put the bytes there. No PYTHONPATH, no NODE_PATH, no runtime wiring.
//
// Three things about the API shape are worth knowing before reading on:
//
//   - The path version is **2018-10-31**, where a function is 2015-03-31,
//     tags are 2017-03-31 and a function URL is 2021-10-31. Lambda
//     versions its paths per operation, not per service.
//   - A layer NAME is not a resource; a layer VERSION is. Publishing is a
//     POST to the name's `versions` collection, which allocates the next
//     number, and there is no way to create or delete a name on its own.
//     So Nimbus stores versions and derives the list of names from them.
//   - A version is IMMUTABLE. Its content can never change, which is why
//     the merged tree is mounted read-only and why nothing re-reads a
//     layer after a function starts.

const typeLambdaLayerVersion = "AWS::Lambda::LayerVersion"

// lambdaLayerVersion is the stored shape, field names from the wire
// because PublishLayerVersion's response and GetLayerVersion's are the
// same document and the provider reads both.
type lambdaLayerVersion struct {
	LayerArn                string   `json:"LayerArn"`
	LayerVersionArn         string   `json:"LayerVersionArn"`
	Version                 int64    `json:"Version"`
	Description             string   `json:"Description,omitempty"`
	CreatedDate             string   `json:"CreatedDate"`
	CompatibleRuntimes      []string `json:"CompatibleRuntimes,omitempty"`
	CompatibleArchitectures []string `json:"CompatibleArchitectures,omitempty"`
	LicenseInfo             string   `json:"LicenseInfo,omitempty"`
	Content                 struct {
		// Location is where the zip could be downloaded from. Real Lambda
		// hands out a presigned S3 URL that expires in ten minutes;
		// Nimbus has nowhere to point and says so rather than inventing a
		// URL that 404s, which would look like an expiry.
		Location   string `json:"Location,omitempty"`
		CodeSha256 string `json:"CodeSha256"`
		CodeSize   int64  `json:"CodeSize"`
	} `json:"Content"`

	// NimbusName is the layer name, which the ARN also carries but which
	// is read far too often to re-parse every time.
	NimbusName string `json:"nimbusName"`
	// NimbusPolicy is the version's resource policy, when one has been
	// added. Recorded and not enforced -- there is only one account here
	// to share with -- and said so in the section that handles it.
	NimbusPolicy *layerPolicy `json:"nimbusPolicy,omitempty"`
	// NimbusZip is the archive itself, base64, because a layer's bytes are
	// what a function mounts and there is nowhere else to keep them. A
	// layer is small by construction -- real Lambda caps the unzipped
	// total at 250 MB across all of a function's layers AND its code.
	NimbusZip string `json:"nimbusZip,omitempty"`
}

func (s *Server) layerARN(name string) string {
	return arn("lambda", s.cfg.Region, s.cfg.AccountID, "layer:"+name)
}

func (s *Server) layerVersionARN(name string, version int64) string {
	return fmt.Sprintf("%s:%d", s.layerARN(name), version)
}

// serveLambdaLayers routes the 2018-10-31 layer paths. Called from
// serveLambda, which has already split the path.
//
// Reports whether it handled the request at all, so an unknown layer path
// still reaches serveLambda's own "not implemented" answer rather than
// being silently absorbed.
func (s *Server) serveLambdaLayers(w http.ResponseWriter, r *http.Request, parts []string) (*apiError, bool) {
	switch {
	// GetLayerVersionByArn is the odd one: a GET on the COLLECTION with
	// the version ARN in the query, where every other read addresses the
	// version by path. The provider uses it on refresh.
	case len(parts) == 2 && r.Method == http.MethodGet && r.URL.Query().Get("Arn") != "":
		return s.getLayerVersionByArn(w, r.URL.Query().Get("Arn")), true
	case len(parts) == 2 && r.Method == http.MethodGet:
		return s.listLayers(w), true
	case len(parts) == 4 && parts[3] == "versions" && r.Method == http.MethodPost:
		return s.publishLayerVersion(w, r, parts[2]), true
	case len(parts) == 4 && parts[3] == "versions" && r.Method == http.MethodGet:
		return s.listLayerVersions(w, parts[2]), true
	case len(parts) == 5 && parts[3] == "versions" && r.Method == http.MethodGet:
		return s.getLayerVersion(w, parts[2], parts[4]), true
	case len(parts) == 5 && parts[3] == "versions" && r.Method == http.MethodDelete:
		return s.deleteLayerVersion(w, parts[2], parts[4]), true

	// The version's resource policy, one segment deeper.
	case len(parts) == 6 && parts[3] == "versions" && parts[5] == "policy" &&
		r.Method == http.MethodPost:
		return s.addLayerVersionPermission(w, r, parts[2], parts[4]), true
	case len(parts) == 6 && parts[3] == "versions" && parts[5] == "policy" &&
		r.Method == http.MethodGet:
		return s.getLayerVersionPolicy(w, parts[2], parts[4]), true
	case len(parts) == 7 && parts[3] == "versions" && parts[5] == "policy" &&
		r.Method == http.MethodDelete:
		return s.removeLayerVersionPermission(w, parts[2], parts[4], parts[6]), true
	}
	return nil, false
}

func (s *Server) publishLayerVersion(w http.ResponseWriter, r *http.Request, name string) *apiError {
	var req struct {
		Description             string   `json:"Description"`
		CompatibleRuntimes      []string `json:"CompatibleRuntimes"`
		CompatibleArchitectures []string `json:"CompatibleArchitectures"`
		LicenseInfo             string   `json:"LicenseInfo"`
		Content                 struct {
			ZipFile  string `json:"ZipFile"`
			S3Bucket string `json:"S3Bucket"`
			S3Key    string `json:"S3Key"`
		} `json:"Content"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	if name == "" {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "LayerName is required"}
	}
	// A layer's content arrives exactly as a function's code does, which
	// is why this reuses lambdaCode: inline base64 or a reference into
	// Nimbus's own S3.
	zip, aerr := s.lambdaCode(req.Content.ZipFile, req.Content.S3Bucket, req.Content.S3Key)
	if aerr != nil {
		return aerr
	}

	// The next version number. Derived from what exists, which is safe
	// here in a way it is NOT for a GCS generation: a layer version is
	// never deleted-then-reissued under the same number without the
	// delete being explicit, and more importantly nothing compares two
	// layer versions for identity -- a function names one and mounts it.
	// Still allocated under the store's lock, because two publishes at
	// once would otherwise both see the same highest number.
	var published *lambdaLayerVersion
	s.layerMu.Lock()
	next := int64(1)
	for _, v := range s.layerVersions(name) {
		if v.Version >= next {
			next = v.Version + 1
		}
	}
	lv := &lambdaLayerVersion{
		LayerArn:                s.layerARN(name),
		LayerVersionArn:         s.layerVersionARN(name, next),
		Version:                 next,
		Description:             req.Description,
		CreatedDate:             lambdaTime(),
		CompatibleRuntimes:      req.CompatibleRuntimes,
		CompatibleArchitectures: req.CompatibleArchitectures,
		LicenseInfo:             req.LicenseInfo,
		NimbusName:              name,
		NimbusZip:               base64.StdEncoding.EncodeToString(zip),
	}
	lv.Content.CodeSha256 = sha256Base64(zip)
	lv.Content.CodeSize = int64(len(zip))
	aerr = s.saveLayerVersion(lv)
	published = lv
	s.layerMu.Unlock()
	if aerr != nil {
		return aerr
	}

	writeJSON(w, 201, published)
	return nil
}

// saveLayerVersion stores one version. Parented to the ACCOUNT rather
// than to the layer name, because a name is not a resource here -- there
// is no record to hang a version off, so a cascade has nothing to reach
// it by and each version is deleted explicitly.
func (s *Server) saveLayerVersion(lv *lambdaLayerVersion) *apiError {
	body, err := json.Marshal(lv)
	if err != nil {
		return &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	s.store.Put(&core.Resource{
		Cloud:    "aws",
		ID:       lv.LayerVersionArn,
		Type:     typeLambdaLayerVersion,
		Name:     fmt.Sprintf("%s:%d", lv.NimbusName, lv.Version),
		ParentID: s.accountARN(),
		Location: s.cfg.Region,
		Body:     body,
	})
	return nil
}

// layerVersions returns every stored version of one layer name, oldest
// first. Read from the store rather than from an index beside it: an
// in-memory index over persisted state is the bug that made a CloudWatch
// log group invisible after a restart.
func (s *Server) layerVersions(name string) []*lambdaLayerVersion {
	prefix := s.layerARN(name) + ":"
	var out []*lambdaLayerVersion
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == typeLambdaLayerVersion && strings.HasPrefix(r.ID, prefix)
	}) {
		var lv lambdaLayerVersion
		if err := json.Unmarshal(res.Body, &lv); err != nil {
			continue
		}
		// The prefix alone is not enough: `my-layer` and `my-layer-two`
		// share no prefix, but a NAME is compared rather than guessed, so
		// this also rejects anything whose remainder is not a number.
		if lv.NimbusName != name {
			continue
		}
		out = append(out, &lv)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out
}

func (s *Server) loadLayerVersion(name, version string) (*lambdaLayerVersion, *apiError) {
	n, err := strconv.ParseInt(version, 10, 64)
	if err != nil {
		return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: fmt.Sprintf("Version number %q is not a number", version)}
	}
	return s.loadLayerVersionARN(s.layerVersionARN(name, n))
}

func (s *Server) loadLayerVersionARN(versionARN string) (*lambdaLayerVersion, *apiError) {
	res, err := s.store.Get(versionARN)
	if err != nil || res.Type != typeLambdaLayerVersion {
		// ResourceNotFoundException is the one the provider is written to
		// tolerate, and the exception type has to be named TWICE in a
		// REST-JSON error -- the header and the body -- which
		// writeJSONError does.
		return nil, &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "Layer version " + versionARN + " not found"}
	}
	var lv lambdaLayerVersion
	if err := json.Unmarshal(res.Body, &lv); err != nil {
		return nil, &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	return &lv, nil
}

func (s *Server) getLayerVersion(w http.ResponseWriter, name, version string) *apiError {
	lv, aerr := s.loadLayerVersion(name, version)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, withoutLayerZip(lv))
	return nil
}

func (s *Server) getLayerVersionByArn(w http.ResponseWriter, arn string) *apiError {
	lv, aerr := s.loadLayerVersionARN(arn)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, withoutLayerZip(lv))
	return nil
}

func (s *Server) deleteLayerVersion(w http.ResponseWriter, name, version string) *apiError {
	n, err := strconv.ParseInt(version, 10, 64)
	if err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: fmt.Sprintf("Version number %q is not a number", version)}
	}
	// Deleting a version that is not there SUCCEEDS, as it does in real
	// Lambda and for the same reason an absent S3 object does: it is what
	// makes a destroy idempotent. Note real Lambda also lets you delete a
	// version a function still references, and so does this -- the
	// function keeps running, because its layer tree was unpacked at
	// start. Refusing would be stricter than AWS.
	s.store.Delete(s.layerVersionARN(name, n))
	w.WriteHeader(204)
	return nil
}

func (s *Server) listLayerVersions(w http.ResponseWriter, name string) *apiError {
	versions := s.layerVersions(name)
	out := make([]any, 0, len(versions))
	// NEWEST first, which is the order real Lambda lists them in and the
	// opposite of how they are stored.
	for i := len(versions) - 1; i >= 0; i-- {
		out = append(out, withoutLayerZip(versions[i]))
	}
	writeJSON(w, 200, map[string]any{"LayerVersions": out})
	return nil
}

// listLayers answers with one entry per NAME, carrying its latest
// version. A name is not stored, so the set is derived from the versions
// -- which is also why a name whose every version has been deleted simply
// stops existing, as it does in AWS.
func (s *Server) listLayers(w http.ResponseWriter) *apiError {
	latest := map[string]*lambdaLayerVersion{}
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == typeLambdaLayerVersion
	}) {
		var lv lambdaLayerVersion
		if err := json.Unmarshal(res.Body, &lv); err != nil {
			continue
		}
		if cur, ok := latest[lv.NimbusName]; !ok || lv.Version > cur.Version {
			held := lv
			latest[lv.NimbusName] = &held
		}
	}
	names := make([]string, 0, len(latest))
	for name := range latest {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]any, 0, len(names))
	for _, name := range names {
		lv := latest[name]
		out = append(out, map[string]any{
			"LayerName":             name,
			"LayerArn":              lv.LayerArn,
			"LatestMatchingVersion": withoutLayerZip(lv),
		})
	}
	writeJSON(w, 200, map[string]any{"Layers": out})
	return nil
}

// withoutLayerZip is what goes on the wire: the stored shape minus the
// archive. The bytes are Nimbus's own bookkeeping and nothing asks for
// them -- and a megabyte of base64 in every list response would be a
// surprising thing to find in the activity feed.
func withoutLayerZip(lv *lambdaLayerVersion) *lambdaLayerVersion {
	out := *lv
	out.NimbusZip = ""
	return &out
}

// layerZips resolves a function's `Layers` to their archives, in the
// order the function listed them, which is the order they merge in.
//
// A reference may be a version ARN or -- per the API -- a bare
// `name:version`, and both are ordinary things for a client to send.
func (s *Server) layerZips(refs []string) ([][]byte, *apiError) {
	var out [][]byte
	for _, ref := range refs {
		lv, aerr := s.resolveLayerRef(ref)
		if aerr != nil {
			return nil, aerr
		}
		zip, err := base64.StdEncoding.DecodeString(lv.NimbusZip)
		if err != nil {
			return nil, &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
		}
		out = append(out, zip)
	}
	return out, nil
}

// resolveLayerRef takes either form of reference.
//
// A version ARN is five colons deep and ends in the number; a short
// reference is `name:version`. Told apart by the `arn:` prefix rather
// than by counting colons, because a layer NAME may not contain one but
// an ARN's account and region fields certainly do.
func (s *Server) resolveLayerRef(ref string) (*lambdaLayerVersion, *apiError) {
	if strings.HasPrefix(ref, "arn:") {
		return s.loadLayerVersionARN(ref)
	}
	name, version, found := strings.Cut(ref, ":")
	if !found {
		return nil, &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: fmt.Sprintf("Layer reference %q names no version. "+
				"Use a layer version ARN, or name:version", ref)}
	}
	return s.loadLayerVersion(name, version)
}

// layerConfig turns the create's list of ARNs into the shape
// GetFunctionConfiguration reports, failing on a reference that names no
// layer.
//
// The two shapes are not a convenience: the create accepts bare ARNs and
// the read answers objects, and the provider flattens the objects back to
// ARNs to compare against its configuration. Reporting the input shape
// would make every plan after a clean apply want to change `layers`.
func (s *Server) layerConfig(refs []string) ([]map[string]any, *apiError) {
	if len(refs) == 0 {
		// An early return that saves work and decides nothing: what
		// keeps `Layers` off the wire is the `omitempty` on the field,
		// which omits an empty slice as readily as a nil one. Worth
		// saying, because the first version of this comment claimed the
		// nil was load-bearing and an injection replacing it with an
		// empty slice broke no test -- correctly, since the behaviour is
		// identical. The rule it is obeying is still real: an empty
		// array echoed back is not the same as absent, and the provider
		// would flatten one into a `layers` block its configuration does
		// not have, the azurerm `additionalCapabilities` lesson one
		// cloud over.
		return nil, nil
	}
	out := make([]map[string]any, 0, len(refs))
	for _, ref := range refs {
		lv, aerr := s.resolveLayerRef(ref)
		if aerr != nil {
			return nil, aerr
		}
		out = append(out, map[string]any{
			"Arn":      lv.LayerVersionArn,
			"CodeSize": lv.Content.CodeSize,
		})
	}
	return out, nil
}

// layerARNsOf reads the ARNs back out of the stored configuration, which
// is the order they merge in.
func layerARNsOf(layers []map[string]any) []string {
	out := make([]string, 0, len(layers))
	for _, l := range layers {
		if a, ok := l["Arn"].(string); ok {
			out = append(out, a)
		}
	}
	return out
}

// unpackLayers writes a function's merged layer tree and returns the
// directory to mount at /opt, or "" when it has no layers.
//
// Shared by the create and the RESTART, which is not tidiness: the mount
// is a start-time flag, so a restart that rebuilt the container without
// this would silently lose /opt -- a function whose configuration still
// named its layers, running without them, with nothing erroring. The
// same shape as the engine reattach that adopted a container and left
// every caller's bookkeeping behind.
func (s *Server) unpackLayers(fn *lambdaFunction) (string, *apiError) {
	if len(fn.Layers) == 0 {
		return "", nil
	}
	zips, aerr := s.layerZips(layerARNsOf(fn.Layers))
	if aerr != nil {
		return "", aerr
	}
	dir := s.lambda.LayersDir(fn.FunctionArn)
	if err := funcs.UnpackAll(zips, dir); err != nil {
		return "", &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	return dir, nil
}

// --- a layer version's resource policy ----------------------------------
//
// What `AddLayerVersionPermission` is FOR is cross-account sharing: a
// layer published in one account, used by functions in another. Nimbus
// has one account, so nothing it grants can ever be exercised -- and
// that is why the surface exists anyway rather than being refused.
//
// Two reasons, and the second is the one that decided it. A policy is
// what makes a layer SHAREABLE, so a client reads it back: an
// `aws_lambda_layer_version_permission` resource stores the statement
// and compares it on every refresh, so a 404 where a policy was just
// written is a permanent diff. And a GetLayerVersionPolicy with nothing
// set must be `ResourceNotFoundException` rather than a generic failure,
// the same tolerance the function's own policy and Key Vault's
// certificate contacts need.
//
// It is RECORDED AND NOT ENFORCED, and this file says so where someone
// will read it -- because "recorded, never enforced" written in a
// comment is exactly what Pub/Sub's `setIamPolicy` claimed while
// throwing the policy away. The difference here is that the policy is
// genuinely stored, round-trips, and is deleted with its version; what
// it cannot do is let a second account in, because there is no second
// account.

// layerPolicy is the stored document plus the revision clients compare.
type layerPolicy struct {
	Document map[string]any `json:"document"`
	Revision string         `json:"revision"`
}

func (s *Server) addLayerVersionPermission(w http.ResponseWriter, r *http.Request, name, version string) *apiError {
	var req struct {
		StatementId    string `json:"StatementId"`
		Action         string `json:"Action"`
		Principal      string `json:"Principal"`
		OrganizationId string `json:"OrganizationId"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	if req.StatementId == "" || req.Action == "" || req.Principal == "" {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "StatementId, Action and Principal are all required"}
	}
	lv, aerr := s.loadLayerVersion(name, version)
	if aerr != nil {
		return aerr
	}

	// `*` as a principal means "any account", which real Lambda allows
	// only together with an OrganizationId. Refused by name rather than
	// quietly accepted, because a layer shared with the world by
	// accident is the one mistake this API can make.
	if req.Principal == "*" && req.OrganizationId == "" {
		return &apiError{Status: 400, Code: "InvalidParameterValueException",
			Message: "Principal \"*\" requires an OrganizationId; " +
				"name an account id to share with one account"}
	}

	statement := map[string]any{
		"Sid":       req.StatementId,
		"Effect":    "Allow",
		"Action":    req.Action,
		"Principal": req.Principal,
		"Resource":  lv.LayerVersionArn,
	}
	if req.OrganizationId != "" {
		statement["Condition"] = map[string]any{
			"StringEquals": map[string]any{"aws:PrincipalOrgID": req.OrganizationId},
		}
	}

	var out map[string]any
	// Under the lock, because two permissions added at once would
	// otherwise both read the same statement list and the second would
	// overwrite the first -- the lost update, on a slice.
	s.layerMu.Lock()
	lv, aerr = s.loadLayerVersion(name, version)
	if aerr == nil {
		if lv.NimbusPolicy == nil {
			lv.NimbusPolicy = &layerPolicy{
				Document: map[string]any{"Version": "2012-10-17", "Statement": []any{}},
			}
		}
		existing, _ := lv.NimbusPolicy.Document["Statement"].([]any)
		// A duplicate Sid is refused, as real Lambda refuses it: two
		// statements with one name cannot both be removed by name.
		for _, raw := range existing {
			if st, ok := raw.(map[string]any); ok && str(st["Sid"]) == req.StatementId {
				aerr = &apiError{Status: 409, Code: "ResourceConflictException",
					Message: "The statement id " + req.StatementId + " already exists"}
				break
			}
		}
		if aerr == nil {
			lv.NimbusPolicy.Document["Statement"] = append(existing, statement)
			lv.NimbusPolicy.Revision = uuidLike()
			aerr = s.saveLayerVersion(lv)
			body, _ := json.Marshal(statement)
			out = map[string]any{"Statement": string(body), "RevisionId": lv.NimbusPolicy.Revision}
		}
	}
	s.layerMu.Unlock()
	if aerr != nil {
		return aerr
	}

	writeJSON(w, 201, out)
	return nil
}

func (s *Server) getLayerVersionPolicy(w http.ResponseWriter, name, version string) *apiError {
	lv, aerr := s.loadLayerVersion(name, version)
	if aerr != nil {
		return aerr
	}
	if lv.NimbusPolicy == nil {
		return &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "No policy is attached to " + lv.LayerVersionArn}
	}
	// A JSON STRING inside the response, not a nested object -- the same
	// shape a function's policy has, and the shape every client parses.
	body, err := json.Marshal(lv.NimbusPolicy.Document)
	if err != nil {
		return &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	writeJSON(w, 200, map[string]any{
		"Policy": string(body), "RevisionId": lv.NimbusPolicy.Revision,
	})
	return nil
}

func (s *Server) removeLayerVersionPermission(w http.ResponseWriter, name, version, sid string) *apiError {
	s.layerMu.Lock()
	defer s.layerMu.Unlock()
	lv, aerr := s.loadLayerVersion(name, version)
	if aerr != nil {
		// Already gone with its version: a destroy has to be idempotent.
		w.WriteHeader(204)
		return nil
	}
	if lv.NimbusPolicy != nil {
		existing, _ := lv.NimbusPolicy.Document["Statement"].([]any)
		kept := []any{}
		for _, raw := range existing {
			if st, ok := raw.(map[string]any); ok && str(st["Sid"]) == sid {
				continue
			}
			kept = append(kept, raw)
		}
		if len(kept) == 0 {
			// The whole policy goes, so a later GET is the
			// ResourceNotFoundException a client tolerates rather than an
			// empty statement list it has to interpret.
			lv.NimbusPolicy = nil
		} else {
			lv.NimbusPolicy.Document["Statement"] = kept
			lv.NimbusPolicy.Revision = uuidLike()
		}
		if aerr := s.saveLayerVersion(lv); aerr != nil {
			return aerr
		}
	}
	w.WriteHeader(204)
	return nil
}
