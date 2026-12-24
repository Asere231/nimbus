package aws

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// The parts of a bucket's configuration kept as the documents they were sent
// as.
//
// A client that has set one reads it back and compares, some of them structure
// by structure, so the document itself is what is stored: `documents` maps the
// sub-resource, and its id where a bucket may have several, to the XML. Each
// is read against its schema before it is kept, and again where it decides.
//
// Four of them -- transfer acceleration, metrics, analytics and intelligent
// tiering -- are about AWS's own network, dashboards and storage. They are
// kept and answered, and nothing here moves or measures because of them.

// severalPerBucket are the configurations a bucket has one of per id, with the
// element each one is.
var severalPerBucket = map[string]string{
	"metrics": "MetricsConfiguration", "analytics": "AnalyticsConfiguration",
	"intelligent-tiering": "IntelligentTieringConfiguration", "inventory": "InventoryConfiguration",
}

// decodeXML reads a document, refusing one with another root element, or with
// something after the end.
func decodeXML(body []byte, root string, into any) *apiError {
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		token, err := dec.Token()
		if err != nil {
			return malformedXML(err)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local != root {
			return malformedXML(fmt.Errorf("the document is a %s, not a %s", start.Name.Local, root))
		}
		if err := dec.DecodeElement(into, &start); err != nil {
			return malformedXML(err)
		}
		return nothingAfter(dec, root)
	}
}

// nothingAfter lets whitespace and comments follow the root element, as they
// may: a file from an editor ends in a newline.
func nothingAfter(dec *xml.Decoder, root string) *apiError {
	for {
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		text, isText := token.(xml.CharData)
		_, isComment := token.(xml.Comment)
		if err != nil || !isComment && !(isText && len(bytes.TrimSpace(text)) == 0) {
			return malformedXML(fmt.Errorf("there is something after the %s", root))
		}
	}
}

func (b *bucket) document(name string) string { return b.Documents[name] }

func (b *bucket) keep(name string, body []byte) {
	if b.Documents == nil {
		b.Documents = map[string]string{}
	}
	b.Documents[name] = string(body)
}

// writeDocument answers with a stored document.
func writeDocument(w http.ResponseWriter, doc string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(200)
	_, _ = io.WriteString(w, doc)
}

// checkDocument reads one of the documents that are kept, and refuses what
// S3 would refuse or Nimbus could not act on.
func checkDocument(b *bucket, sub string, body []byte) *apiError {
	switch sub {
	case "cors":
		_, aerr := parseCORS(body)
		return aerr
	case "website":
		_, aerr := parseWebsite(body)
		return aerr
	case "accelerate":
		var doc struct{ Status string }
		if aerr := decodeXML(body, "AccelerateConfiguration", &doc); aerr != nil {
			return aerr
		}
		if doc.Status != "Enabled" && doc.Status != "Suspended" {
			return malformedXML(fmt.Errorf("Status is %q; it must be Enabled or Suspended", doc.Status))
		}
		if strings.Contains(b.Name, ".") {
			return errorf(400, "InvalidRequest", "S3 Transfer Acceleration is not supported for buckets with periods (.) in their names")
		}
		return nil
	case "requestPayment":
		var doc struct{ Payer string }
		if aerr := decodeXML(body, "RequestPaymentConfiguration", &doc); aerr != nil {
			return aerr
		}
		if doc.Payer != "Requester" && doc.Payer != "BucketOwner" {
			return malformedXML(fmt.Errorf("Payer is %q; it must be Requester or BucketOwner", doc.Payer))
		}
		return nil
	case "inventory":
		return errorf(501, "NotImplemented", "Nimbus does not write S3 inventory reports, so an inventory configuration is refused rather than kept")
	}
	return errorf(500, "InternalError", "?%s is not a kept document", sub)
}

// tiered is the parts of the three id-keyed documents that S3 checks.
type tiered struct {
	ID       string `xml:"Id"`
	Status   string
	Tierings []struct {
		Days       int
		AccessTier string
	} `xml:"Tiering"`
	Analysis *struct{} `xml:"StorageClassAnalysis"`
}

func checkSeveral(sub, id string, body []byte) *apiError {
	var doc tiered
	if aerr := decodeXML(body, severalPerBucket[sub], &doc); aerr != nil {
		return aerr
	}
	if id == "" || doc.ID != id {
		return errorf(400, "InvalidArgument", "The id in the request is %q and the one in the document is %q", id, doc.ID)
	}
	switch sub {
	case "analytics":
		if doc.Analysis == nil {
			return malformedXML(fmt.Errorf("StorageClassAnalysis is required"))
		}
	case "intelligent-tiering":
		if doc.Status != "Enabled" && doc.Status != "Disabled" {
			return malformedXML(fmt.Errorf("Status is %q; it must be Enabled or Disabled", doc.Status))
		}
		if len(doc.Tierings) == 0 {
			return malformedXML(fmt.Errorf("a Tiering is required"))
		}
		for _, t := range doc.Tierings {
			least := map[string]int{"ARCHIVE_ACCESS": 90, "DEEP_ARCHIVE_ACCESS": 180}[t.AccessTier]
			if least == 0 {
				return malformedXML(fmt.Errorf("AccessTier is %q; it must be ARCHIVE_ACCESS or DEEP_ARCHIVE_ACCESS", t.AccessTier))
			}
			if t.Days < least || t.Days > 730 {
				return errorf(400, "InvalidArgument", "'Days' for %s must be between %d and 730", t.AccessTier, least)
			}
		}
	}
	return nil
}

// serveSeveral is GET, PUT and DELETE of the configurations with an id, and
// the listing that GET is without one.
func (s *Server) serveSeveral(w http.ResponseWriter, r *http.Request, b *bucket, sub string) *apiError {
	id := r.URL.Query().Get("id")
	name := sub + "/" + id
	missing := &apiError{Status: 404, Code: "NoSuchConfiguration",
		Message: "The specified configuration does not exist.", Resource: "/" + b.Name}
	switch r.Method {
	case http.MethodPut:
		body, aerr := readS3Body(r, 1<<20)
		if aerr != nil {
			return aerr
		}
		if sub == "inventory" {
			return checkDocument(b, sub, body)
		}
		if aerr := checkSeveral(sub, id, body); aerr != nil {
			return aerr
		}
		return s.writeBucketConfig(w, 200, b.Name, func(b *bucket) *apiError {
			b.keep(name, body)
			return nil
		})
	case http.MethodDelete:
		return s.writeBucketConfig(w, 204, b.Name, func(b *bucket) *apiError {
			if b.document(name) == "" {
				return missing
			}
			delete(b.Documents, name)
			return nil
		})
	case http.MethodGet:
		if id != "" {
			doc := b.document(name)
			if doc == "" {
				return missing
			}
			writeDocument(w, doc)
			return nil
		}
		var out strings.Builder
		element := severalPerBucket[sub]
		fmt.Fprintf(&out, `<?xml version="1.0" encoding="UTF-8"?><List%sResult xmlns="%s"><IsTruncated>false</IsTruncated>`, element+"s", s3Namespace)
		for _, key := range sortedKeys(b.Documents) {
			if strings.HasPrefix(key, sub+"/") {
				out.WriteString(withoutProlog(b.Documents[key]))
			}
		}
		fmt.Fprintf(&out, "</List%sResult>", element+"s")
		writeDocument(w, out.String())
		return nil
	}
	return errorf(405, "MethodNotAllowed", "%s on ?%s", r.Method, sub)
}

// withoutProlog is a document that can stand inside another.
func withoutProlog(doc string) string {
	if strings.HasPrefix(strings.TrimSpace(doc), "<?xml") {
		_, doc, _ = strings.Cut(doc, "?>")
	}
	return strings.TrimSpace(doc)
}

// checkPolicy refuses a bucket policy that is not one.
func checkPolicy(body []byte) *apiError {
	var doc struct{ Statement json.RawMessage }
	if json.Unmarshal(body, &doc) != nil {
		return errorf(400, "MalformedPolicy", "This policy contains invalid Json")
	}
	if len(doc.Statement) == 0 {
		return errorf(400, "MalformedPolicy", "Missing required field Statement")
	}
	return nil
}

// --- requester pays ---------------------------------------------------------

// payer refuses an anonymous request to a Requester Pays bucket: "anonymous
// access to that bucket is not allowed", as there would be nobody to charge.
// Everybody who signs is in the one account there is, which owns the bucket
// and needs no x-amz-request-payer.
func (s *Server) payer(r *http.Request, b *bucket) *apiError {
	if accessKeyOf(r) != "" || !strings.Contains(b.document("requestPayment"), ">Requester<") {
		return nil
	}
	return &apiError{Status: 403, Code: "AccessDenied", Resource: r.URL.Path,
		Message: "Access Denied: the bucket is a Requester Pays bucket, which takes no anonymous requests"}
}

// --- cross-origin requests --------------------------------------------------

type corsRule struct {
	AllowedOrigins []string `xml:"AllowedOrigin"`
	AllowedMethods []string `xml:"AllowedMethod"`
	AllowedHeaders []string `xml:"AllowedHeader"`
	ExposeHeaders  []string `xml:"ExposeHeader"`
	MaxAge         *int     `xml:"MaxAgeSeconds"`
	// Credentials is what a function URL says and a bucket cannot: S3 allows
	// them for every origin that is named.
	Credentials bool `xml:"-"`
}

func parseCORS(body []byte) ([]corsRule, *apiError) {
	var doc struct {
		Rules []corsRule `xml:"CORSRule"`
	}
	if aerr := decodeXML(body, "CORSConfiguration", &doc); aerr != nil {
		return nil, aerr
	}
	if len(doc.Rules) == 0 || len(doc.Rules) > 100 {
		return nil, malformedXML(fmt.Errorf("a CORS configuration has 1 to 100 rules, not %d", len(doc.Rules)))
	}
	for i, rule := range doc.Rules {
		if len(rule.AllowedOrigins) == 0 || len(rule.AllowedMethods) == 0 {
			return nil, malformedXML(fmt.Errorf("a CORSRule needs an AllowedOrigin and an AllowedMethod"))
		}
		for _, m := range rule.AllowedMethods {
			if !slices.Contains([]string{"GET", "PUT", "POST", "DELETE", "HEAD"}, m) {
				return nil, errorf(400, "InvalidRequest", "Found unsupported HTTP method in CORS config. Unsupported method is %s", m)
			}
		}
		for _, v := range append(slices.Clone(rule.AllowedOrigins), rule.AllowedHeaders...) {
			if strings.Count(v, "*") > 1 {
				return nil, errorf(400, "InvalidRequest", "%q can not have more than one wildcard.", v)
			}
		}
		for j := range rule.ExposeHeaders {
			if strings.Contains(rule.ExposeHeaders[j], "*") {
				return nil, errorf(400, "InvalidRequest", "ExposeHeader %q contains wildcard. We currently do not support wildcard for ExposeHeader.", rule.ExposeHeaders[j])
			}
		}
		doc.Rules[i].Credentials = !slices.Contains(rule.AllowedOrigins, "*")
	}
	return doc.Rules, nil
}

// corsMatch finds the first rule that allows a request, as S3 does: by its
// origin, its method and, for a preflight, every header it means to send.
func corsMatch(rules []corsRule, origin, method, headers string) *corsRule {
	oneOf := func(allowed []string, v string) bool {
		return slices.ContainsFunc(allowed, func(a string) bool { return logTextMatch(strings.ToLower(v), strings.ToLower(a)) })
	}
	for i, rule := range rules {
		if !oneOf(rule.AllowedOrigins, origin) || !(slices.Contains(rule.AllowedMethods, method) || slices.Contains(rule.AllowedMethods, "*")) {
			continue
		}
		allowed := true
		for _, h := range strings.Split(headers, ",") {
			if h = strings.TrimSpace(h); h != "" {
				allowed = allowed && oneOf(rule.AllowedHeaders, h)
			}
		}
		if allowed {
			return &rules[i]
		}
	}
	return nil
}

// allow writes the headers a browser looks for.
func (rule *corsRule) allow(h http.Header, origin, headers string) {
	if slices.Contains(rule.AllowedOrigins, "*") && !rule.Credentials {
		origin = "*"
	}
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Methods", strings.Join(rule.AllowedMethods, ", "))
	if headers != "" {
		h.Set("Access-Control-Allow-Headers", strings.ToLower(headers))
	}
	if len(rule.ExposeHeaders) > 0 {
		h.Set("Access-Control-Expose-Headers", strings.Join(rule.ExposeHeaders, ", "))
	}
	if rule.MaxAge != nil {
		h.Set("Access-Control-Max-Age", strconv.Itoa(*rule.MaxAge))
	}
	if rule.Credentials {
		h.Set("Access-Control-Allow-Credentials", "true")
	}
	h.Set("Vary", "Origin, Access-Control-Request-Headers, Access-Control-Request-Method")
}

func (s *Server) bucketCORS(name string) []corsRule {
	b, aerr := s.loadBucket(name)
	if aerr != nil || b.document("cors") == "" {
		return nil
	}
	rules, _ := parseCORS([]byte(b.document("cors")))
	return rules
}

// s3Preflight answers a browser's OPTIONS. It carries no credentials and asks
// for none: what it learns is which rule the bucket has.
func (s *Server) s3Preflight(w http.ResponseWriter, r *http.Request) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	origin, method := r.Header.Get("Origin"), r.Header.Get("Access-Control-Request-Method")
	fail := func(status int, code, message string) string {
		writeError(w, "s3", &apiError{Status: status, Code: code, Message: message, Resource: r.URL.Path})
		return "s3 OPTIONS " + r.URL.Path + ": " + message
	}
	switch rules := s.bucketCORS(name); {
	case origin == "":
		return fail(400, "BadRequest", "Insufficient information. Origin request header needed.")
	case method == "":
		return fail(400, "BadRequest", "Invalid Access-Control-Request-Method: null")
	case rules == nil:
		return fail(403, "AccessForbidden", "CORSResponse: CORS is not enabled for this bucket.")
	default:
		headers := r.Header.Get("Access-Control-Request-Headers")
		rule := corsMatch(rules, origin, method, headers)
		if rule == nil {
			return fail(403, "AccessForbidden", "CORSResponse: This CORS request is not allowed. This is usually because "+
				"the evalution of Origin, request method / Access-Control-Request-Method or Access-Control-Request-Headers "+
				"are not whitelisted by the resource's CORS spec.")
		}
		rule.allow(w.Header(), origin, headers)
		w.WriteHeader(200)
		return ""
	}
}

// crossOrigin adds the headers to an ordinary response.
func (s *Server) crossOrigin(w http.ResponseWriter, r *http.Request, bucket string) {
	origin := r.Header.Get("Origin")
	if origin == "" || bucket == "" {
		return
	}
	if rule := corsMatch(s.bucketCORS(bucket), origin, r.Method, ""); rule != nil {
		rule.allow(w.Header(), origin, "")
	}
}
