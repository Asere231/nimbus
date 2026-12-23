package azure

import (
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/mqtt"
	"github.com/Asere231/nimbus/internal/sqlfilter"
)

// WHO AN MQTT CLIENT IS AND WHAT IT MAY DO.
//
// A client proves itself with the certificate of its TLS connection: one whose
// thumbprint its client resource lists, or one signed by a CA certificate of
// the namespace, with the client's authentication name in the field the
// resource says. Or, over MQTT 5, with a Microsoft Entra token, and then it
// needs no client resource. "In both modes … we expect the client
// authentication name to be provided either in the username field of the
// connect packet or in one of the client certificate fields", those the
// namespace lists as alternatives.
//
// A certificate's client may use a topic through a permission binding: of a
// group it is in, for a topic space that has the topic. A token's client may
// use a topic space's topics when its roles say so, which is asked with
// --enforce-iam; without that it may use every topic space's. A topic in no
// topic space is nobody's.
//
// Two readings of Microsoft's pages: "Subject" is compared with the whole
// distinguished name and with its common name, since the tutorials have the
// authentication name as the latter; and a thumbprint is SHA-256, which their
// `step certificate fingerprint` prints, or SHA-1.

type mqttPolicy struct {
	s  *Server
	ns string
}

var certificateFields = map[string]func(*x509.Certificate) []string{
	"subjectmatchesauthenticationname": func(c *x509.Certificate) []string { return []string{c.Subject.CommonName, c.Subject.String()} },
	"dnsmatchesauthenticationname":     func(c *x509.Certificate) []string { return c.DNSNames },
	"urimatchesauthenticationname": func(c *x509.Certificate) (out []string) {
		for _, u := range c.URIs {
			out = append(out, u.String())
		}
		return
	},
	"ipmatchesauthenticationname": func(c *x509.Certificate) (out []string) {
		for _, ip := range c.IPAddresses {
			out = append(out, ip.String())
		}
		return
	},
	"emailmatchesauthenticationname": func(c *x509.Certificate) []string { return c.EmailAddresses },
}

func (p *mqttPolicy) namespace() (*core.Resource, map[string]any) {
	ns, err := p.s.store.Get(p.ns)
	if err != nil {
		return nil, nil
	}
	c, on := mqttSettings(ns)
	if !on {
		return nil, nil
	}
	return ns, c
}

func (p *mqttPolicy) Settings() mqtt.Settings {
	_, c := p.namespace()
	hours, _ := c["maximumSessionExpiryInHours"].(float64)
	n, _ := c["maximumClientSessionsPerAuthenticationName"].(float64)
	return mqtt.Settings{MaxSessions: max(int(n), 1), MaxExpiry: time.Duration(max(hours, 1) * float64(time.Hour))}
}

func (p *mqttPolicy) client(name string) *core.Resource {
	for _, c := range p.s.mqttChildren(p.ns, typeMQTTClient) {
		if strings.EqualFold(str(resourceProps(c)["authenticationName"]), name) {
			return c
		}
	}
	return nil
}

func unauthenticated(format string, args ...any) *mqtt.Fault {
	return &mqtt.Fault{Code: mqtt.NotAuthorized, Text: fmt.Sprintf(format, args...), Kind: "ClientAuthenticationError"}
}

func (p *mqttPolicy) Authenticate(l *mqtt.Login) (mqtt.Client, *mqtt.Fault) {
	none := mqtt.Client{}
	ns, cfg := p.namespace()
	if ns == nil {
		return none, unauthenticated("the namespace has no MQTT broker")
	}
	if why := networkRefusal(resourceProps(ns), l.Remote); why != "" {
		return none, &mqtt.Fault{Code: mqtt.NotAuthorized, Text: why, Kind: "IpForbidden"}
	}
	now := time.Now()
	switch l.Method {
	case "":
	case "OAUTH2-JWT":
		header := "Bearer " + string(l.Data)
		if why := entraTokenRefusal(header, now, "Event Grid", eventGridAudience); why != "" {
			return none, unauthenticated("%s", why)
		}
		c := mqtt.Client{Name: objectIDFromToken(header), Token: true}
		c.Until, _ = unixClaim(bearerClaims(header)["exp"])
		return c, nil
	default:
		return none, &mqtt.Fault{Code: mqtt.BadAuthMethod, Text: "the authentication method " + l.Method + " is not supported: use a client certificate, or OAUTH2-JWT with a Microsoft Entra token"}
	}
	if len(l.Certificates) == 0 {
		return none, unauthenticated("the client showed no certificate in its TLS connection, and no Microsoft Entra token")
	}
	cert := l.Certificates[0]
	name := l.Username
	if name == "" {
		auth, _ := cfg["clientAuthentication"].(map[string]any)
		for _, raw := range asSlice(auth["alternativeAuthenticationNameSources"]) {
			field := strings.TrimPrefix(strings.ToLower(str(raw)), "clientcertificate")
			for _, v := range certificateFields[field+"matchesauthenticationname"](cert) {
				if v != "" && (name == "" || p.client(name) == nil) {
					name = v
				}
			}
			if name != "" {
				break
			}
		}
	}
	if name == "" {
		return none, unauthenticated("the CONNECT has no username, and the namespace's alternativeAuthenticationNameSources find no name in the certificate")
	}
	res := p.client(name)
	if res == nil {
		return none, unauthenticated("no client has the authentication name %q", name)
	}
	props := resourceProps(res)
	name = str(props["authenticationName"])
	if !eq(str(props["state"]), "Enabled") {
		return none, unauthenticated("the client %q is disabled", name)
	}
	if why := p.certificateRefusal(cert, name, props, now); why != "" {
		return none, unauthenticated("%s", why)
	}
	return mqtt.Client{Name: name, Until: cert.NotAfter}, nil
}

func (p *mqttPolicy) certificateRefusal(cert *x509.Certificate, name string, props map[string]any, now time.Time) string {
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return fmt.Sprintf("the client's certificate is valid from %s to %s", cert.NotBefore.UTC().Format(time.RFC3339), cert.NotAfter.UTC().Format(time.RFC3339))
	}
	auth, _ := props["clientCertificateAuthentication"].(map[string]any)
	scheme := strings.ToLower(str(auth["validationScheme"]))
	if scheme == "thumbprintmatch" {
		one, two := sha1.Sum(cert.Raw), sha256.Sum256(cert.Raw)
		for _, raw := range asSlice(auth["allowedThumbprints"]) {
			want := strings.ToLower(strings.NewReplacer(":", "", " ", "").Replace(str(raw)))
			if want == hex.EncodeToString(one[:]) || want == hex.EncodeToString(two[:]) {
				return ""
			}
		}
		return "the certificate's thumbprint, " + hex.EncodeToString(two[:]) + ", is not one the client " + name + " may have"
	}
	field := certificateFields[scheme]
	if field == nil {
		return "the client " + name + " has no validation scheme"
	}
	found := false
	for _, v := range field(cert) {
		found = found || strings.EqualFold(v, name)
	}
	if !found {
		return fmt.Sprintf("the certificate does not have the authentication name %q where %s looks for it", name, str(auth["validationScheme"]))
	}
	// "The immediate parent certificate of the client certificate" is what a
	// namespace is given, so each is a root here, and what else the client
	// sent is not looked at.
	roots := x509.NewCertPool()
	for _, ca := range p.s.mqttChildren(p.ns, typeMQTTCA) {
		if c, err := readCA(str(resourceProps(ca)["encodedCertificate"])); err == nil {
			roots.AddCert(c)
		}
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return "the client's certificate is not signed by one of the namespace's CA certificates: " + err.Error()
	}
	return ""
}

func (p *mqttPolicy) Valid(c mqtt.Client) bool {
	if ns, _ := p.namespace(); ns == nil {
		return false
	}
	if c.Token {
		return true
	}
	res := p.client(c.Name)
	return res != nil && eq(str(resourceProps(res)["state"]), "Enabled")
}

func (p *mqttPolicy) MayPublish(c mqtt.Client, topic string) bool {
	return p.may(c, topic, "Publisher", "Microsoft.EventGrid/topicSpaces/publish/action")
}

func (p *mqttPolicy) MaySubscribe(c mqtt.Client, filter string) bool {
	return p.may(c, filter, "Subscriber", "Microsoft.EventGrid/topicSpaces/subscribe/action")
}

func (p *mqttPolicy) may(c mqtt.Client, filter, permission, action string) bool {
	if c.Token {
		for _, space := range p.s.mqttChildren(p.ns, typeMQTTTopicSpace) {
			if spaceCovers(space, c.Name, nil, filter) && p.role(c, action, space.ID) {
				return true
			}
		}
		return false
	}
	res := p.client(c.Name)
	if res == nil {
		return false
	}
	attrs, _ := resourceProps(res)["attributes"].(map[string]any)
	for _, b := range p.s.mqttChildren(p.ns, typeMQTTBinding) {
		props := resourceProps(b)
		if !eq(str(props["permission"]), permission) || !p.inGroup(str(props["clientGroupName"]), c.Name, attrs) {
			continue
		}
		if space, err := p.s.store.Get(p.ns + "/topicSpaces/" + str(props["topicSpaceName"])); err == nil && spaceCovers(space, c.Name, attrs, filter) {
			return true
		}
	}
	return false
}

func (p *mqttPolicy) role(c mqtt.Client, action, scope string) bool {
	if !p.s.cfg.EnforceIAM {
		return true
	}
	who := p.s.principalFor(c.Name)
	return who.Unrestricted || authz.Evaluate(authz.Request{Principal: who, Action: action, Resource: scope,
		Context: map[string]string{PlaneKey: DataPlane}}, p.s.rulesFor(who.ID)).Allowed
}

func (p *mqttPolicy) inGroup(group, name string, attrs map[string]any) bool {
	if group == allClients {
		return true
	}
	res, err := p.s.store.Get(p.ns + "/clientGroups/" + group)
	if err != nil {
		return false
	}
	f, err := sqlfilter.Parse(sqlfilter.ClientGroup, str(resourceProps(res)["query"]))
	return err == nil && f.Match(func(field string) (any, bool) {
		if strings.EqualFold(field, "authenticationName") {
			return name, true
		}
		if k, ok := strings.CutPrefix(field, "attributes."); ok {
			v, ok := attrs[k]
			return v, ok
		}
		return nil, false
	})
}

func spaceCovers(space *core.Resource, name string, attrs map[string]any, filter string) bool {
	for _, raw := range asSlice(resourceProps(space)["topicTemplates"]) {
		for _, t := range expandTemplate(str(raw), name, attrs) {
			if mqtt.Covers(t, filter) {
				return true
			}
		}
	}
	return false
}

// expandTemplate puts a client's values in a template's variables, giving one
// filter for each value of a list. A value the client does not have, or that
// would be more than a part of one level, gives none.
func expandTemplate(template, name string, attrs map[string]any) []string {
	loc := mqttVariable.FindStringSubmatchIndex(template)
	if loc == nil {
		return []string{template}
	}
	field, suffix := template[loc[2]:loc[3]], ""
	if loc[4] >= 0 {
		suffix = template[loc[4]:loc[5]]
	}
	var values []string
	if key, ok := strings.CutPrefix(field, "attributes."); ok {
		values = attributeText(attrs[key])
	} else {
		values = []string{name}
	}
	var out []string
	for _, v := range values {
		if v == "" || strings.ContainsAny(v, "/+#\x00") {
			continue
		}
		for _, rest := range expandTemplate(template[loc[1]:], name, attrs) {
			out = append(out, template[:loc[0]]+v+suffix+rest)
		}
	}
	return out
}

func attributeText(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case float64:
		return []string{strconv.FormatInt(int64(x), 10)}
	case []any:
		var out []string
		for _, one := range x {
			out = append(out, attributeText(one)...)
		}
		return out
	}
	return nil
}

func (p *mqttPolicy) Refused(who, why string) {
	p.s.bus.Publish(core.Event{Kind: "request", Cloud: "azure", Method: "MQTT", Path: p.ns, Status: 400, Note: who + ": " + why})
}
