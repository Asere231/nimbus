package aws

import (
	"encoding/xml"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// A bucket as a website.
//
// The website endpoint is a different server from the API: it takes GET and
// HEAD, from anybody, resolves a path to a page the way a web server does, and
// answers errors in HTML. In AWS it is a hostname,
// {bucket}.s3-website-{region}.amazonaws.com, over HTTP only. Here it is
// {bucket}.s3-website.nimbus.localhost on the AWS port, which resolves to this
// machine with nothing installed. Any host with ".s3-website" after the bucket
// is taken, so a request sent here for the real name works too.
//
// A page is served as an anonymous request would be: under --enforce-iam the
// bucket policy, or an ACL, has to make it public.

const websiteLabel = ".s3-website"

type websiteConfig struct {
	Index string `xml:"IndexDocument>Suffix"`
	Error string `xml:"ErrorDocument>Key"`
	All   *struct {
		HostName string
		Protocol string
	} `xml:"RedirectAllRequestsTo"`
	Rules []routingRule `xml:"RoutingRules>RoutingRule"`
}

type routingRule struct {
	Condition *struct {
		Prefix *string `xml:"KeyPrefixEquals"`
		Code   string  `xml:"HttpErrorCodeReturnedEquals"`
	}
	Redirect struct {
		HostName             string
		Protocol             string
		HttpRedirectCode     string
		ReplaceKeyPrefixWith *string
		ReplaceKeyWith       *string
	}
}

func parseWebsite(body []byte) (*websiteConfig, *apiError) {
	var c websiteConfig
	if aerr := decodeXML(body, "WebsiteConfiguration", &c); aerr != nil {
		return nil, aerr
	}
	bad := func(format string, args ...any) (*websiteConfig, *apiError) {
		return nil, errorf(400, "InvalidArgument", format, args...)
	}
	protocol := func(p string) bool { return p == "" || p == "http" || p == "https" }
	if c.All != nil {
		if c.Index != "" || c.Error != "" || len(c.Rules) > 0 {
			return bad("RedirectAllRequestsTo cannot be provided in conjunction with other Routing Rules.")
		}
		if c.All.HostName == "" || !protocol(c.All.Protocol) {
			return bad("RedirectAllRequestsTo needs a HostName, and http or https for a Protocol")
		}
		return &c, nil
	}
	if c.Index == "" || strings.Contains(c.Index, "/") {
		return bad("The IndexDocument Suffix is not well formed")
	}
	if len(c.Rules) > 50 {
		return bad("The number of routing rules is %d; the most is 50", len(c.Rules))
	}
	for _, rule := range c.Rules {
		to := rule.Redirect
		if rule.Condition != nil {
			if rule.Condition.Prefix == nil && rule.Condition.Code == "" {
				return bad("Condition cannot be empty. To redirect all requests without a condition, the condition element shouldn't be present.")
			}
			if n, err := strconv.Atoi(rule.Condition.Code); rule.Condition.Code != "" && (err != nil || n < 400 || n > 599) {
				return bad("The provided HTTP error code (%s) is not valid. Valid codes are 4XX or 5XX.", rule.Condition.Code)
			}
		}
		if to.HostName == "" && to.Protocol == "" && to.HttpRedirectCode == "" && to.ReplaceKeyPrefixWith == nil && to.ReplaceKeyWith == nil {
			return bad("Redirect must have at least one child element")
		}
		if to.ReplaceKeyPrefixWith != nil && to.ReplaceKeyWith != nil {
			return bad("You can only define ReplaceKeyPrefix or ReplaceKey but not both.")
		}
		if !protocol(to.Protocol) {
			return bad("Invalid protocol, protocol can be http or https. If not defined the protocol will be selected automatically.")
		}
		if n, err := strconv.Atoi(to.HttpRedirectCode); to.HttpRedirectCode != "" && (err != nil || n < 301 || n > 399) {
			return bad("The provided HTTP redirect code (%s) is not valid. Valid codes are 3XX except 300.", to.HttpRedirectCode)
		}
	}
	return &c, nil
}

// websiteBucket is the bucket a website hostname names.
func websiteBucket(r *http.Request) (string, bool) {
	name, rest, found := strings.Cut(r.Host, websiteLabel)
	return name, found && name != "" && (rest == "" || strings.ContainsRune(".-:", rune(rest[0])))
}

// WebsiteURL is where a bucket's website answers.
func (s *Server) websiteURL(name string) string {
	return "http://" + name + websiteLabel + ".nimbus.localhost" + s.publicPort()
}

func (s *Server) publicPort() string {
	if i := strings.LastIndex(s.cfg.PublicURL, ":"); i > len("https:") {
		return s.cfg.PublicURL[i:]
	}
	return ""
}

// websiteFault is an error page before it is written.
type websiteFault struct {
	status        int
	code, message string
	key           string
}

func (s *Server) serveWebsite(w http.ResponseWriter, r *http.Request, name string) string {
	fail := func(f websiteFault) string {
		writeWebsiteFault(w, r, f)
		return fmt.Sprintf("website %s: %d %s", name, f.status, f.code)
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return fail(websiteFault{405, "MethodNotAllowed", "The specified method is not allowed against this resource.", ""})
	}
	b, aerr := s.loadBucket(name)
	if aerr != nil {
		return fail(websiteFault{404, "NoSuchBucket", "The specified bucket does not exist", ""})
	}
	if b.document("website") == "" {
		return fail(websiteFault{404, "NoSuchWebsiteConfiguration", "The specified bucket does not have a website configuration", ""})
	}
	site, aerr := parseWebsite([]byte(b.document("website")))
	if aerr != nil {
		return fail(websiteFault{500, "InternalError", aerr.Message, ""})
	}
	s.crossOrigin(w, r, name)
	w, done := s.logged(w, r, name, strings.TrimPrefix(r.URL.Path, "/"), "WEBSITE")
	defer done()
	path := strings.TrimPrefix(r.URL.Path, "/")
	if site.All != nil {
		http.Redirect(w, r, orDefault(site.All.Protocol, "http")+"://"+site.All.HostName+"/"+path, http.StatusMovedPermanently)
		return ""
	}
	if rule := site.rule(path, 0); rule != nil {
		rule.follow(w, r, path)
		return ""
	}

	// Whoever asks is anybody, and asks for a page: this endpoint knows no
	// credentials and no query, so a versionId in one picks nothing.
	r = r.Clone(r.Context())
	r.URL.RawQuery = ""
	r.Header.Del("Authorization")
	key := path
	if key == "" || strings.HasSuffix(key, "/") {
		key += site.Index
	}
	info, fault := s.page(r, b, key)
	if fault != nil && fault.status == 404 && key == path {
		// "It first looks for the object with the key name x. If the object
		// is not found, S3 determines that the request is for subfolder x".
		if _, missing := s.page(r, b, path+"/"+site.Index); missing == nil {
			w.Header().Set("Location", "/"+path+"/")
			w.WriteHeader(http.StatusFound)
			return ""
		}
	}
	if fault == nil {
		if to := info.Headers["x-amz-website-redirect-location"]; to != "" {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusMovedPermanently)
			return ""
		}
		if aerr := s.getObject(w, r, b, key, r.Method == http.MethodGet); aerr != nil {
			return fail(websiteFault{aerr.Status, aerr.Code, aerr.Message, key})
		}
		return ""
	}
	if rule := site.rule(path, fault.status); rule != nil {
		rule.follow(w, r, path)
		return ""
	}
	if site.Error != "" {
		if data, page, ok := s.objects.get(b.Name, site.Error); ok && !page.DeleteMarker {
			if _, unreadable := s.page(r, b, site.Error); unreadable == nil {
				w.Header().Set("x-amz-error-code", fault.code)
				w.Header().Set("x-amz-error-message", fault.message)
				w.Header().Set("Content-Type", page.ContentType)
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.WriteHeader(fault.status)
				if r.Method == http.MethodGet {
					_, _ = w.Write(data)
				}
				return fmt.Sprintf("website %s: %d %s", name, fault.status, fault.code)
			}
		}
	}
	return fail(*fault)
}

// page asks whether an anonymous caller may read a key, and whether it is
// there.
func (s *Server) page(r *http.Request, b *bucket, key string) (objectInfo, *websiteFault) {
	if aerr := s.payer(r, b); aerr != nil {
		return objectInfo{}, &websiteFault{403, "AccessDenied", "Access Denied", ""}
	}
	_, info, ok := s.objects.get(b.Name, key)
	there := ok && !info.DeleteMarker
	if there && s.cfg.EnforceIAM {
		if d := s.decide(anonymousS3Caller(), "s3:GetObject", b.ARN+"/"+key, s.conditionContext(r, anonymousS3Caller().Principal)); !d.Allowed {
			return info, &websiteFault{403, "AccessDenied", "Access Denied", ""}
		}
	}
	if !there {
		return info, &websiteFault{404, "NoSuchKey", "The specified key does not exist.", key}
	}
	return info, nil
}

// rule is the first routing rule for a key, with an error or, as 0, without.
func (c *websiteConfig) rule(key string, status int) *routingRule {
	i := slices.IndexFunc(c.Rules, func(rule routingRule) bool {
		on := rule.Condition
		if on == nil {
			return status == 0
		}
		if on.Prefix != nil && !strings.HasPrefix(key, *on.Prefix) {
			return false
		}
		if on.Code == "" {
			return status == 0
		}
		return on.Code == strconv.Itoa(status)
	})
	if i < 0 {
		return nil
	}
	return &c.Rules[i]
}

func (rule *routingRule) follow(w http.ResponseWriter, r *http.Request, key string) {
	to := rule.Redirect
	switch {
	case to.ReplaceKeyWith != nil:
		key = *to.ReplaceKeyWith
	case to.ReplaceKeyPrefixWith != nil:
		prefix := ""
		if rule.Condition != nil && rule.Condition.Prefix != nil {
			prefix = *rule.Condition.Prefix
		}
		key = *to.ReplaceKeyPrefixWith + strings.TrimPrefix(key, prefix)
	}
	code := http.StatusMovedPermanently
	if n, err := strconv.Atoi(to.HttpRedirectCode); err == nil {
		code = n
	}
	w.Header().Set("Location", orDefault(to.Protocol, "http")+"://"+orDefault(to.HostName, r.Host)+"/"+key)
	w.WriteHeader(code)
}

func writeWebsiteFault(w http.ResponseWriter, r *http.Request, f websiteFault) {
	title := fmt.Sprintf("%d %s", f.status, http.StatusText(f.status))
	var body strings.Builder
	fmt.Fprintf(&body, "<html>\n<head><title>%s</title></head>\n<body>\n<h1>%s</h1>\n<ul>\n<li>Code: %s</li>\n<li>Message: %s</li>\n",
		title, title, f.code, html.EscapeString(f.message))
	if f.key != "" {
		fmt.Fprintf(&body, "<li>Key: %s</li>\n", html.EscapeString(f.key))
	}
	body.WriteString("</ul>\n<hr/>\n</body>\n</html>\n")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(body.Len()))
	w.Header().Set("x-amz-error-code", f.code)
	w.WriteHeader(f.status)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(body.String()))
	}
}

// bucketVersioningXML is a versioning configuration, in and out.
type bucketVersioningXML struct {
	XMLName   xml.Name `xml:"VersioningConfiguration"`
	Xmlns     string   `xml:"xmlns,attr,omitempty"`
	Status    string   `xml:"Status,omitempty"`
	MFADelete string   `xml:"MfaDelete,omitempty"`
}
