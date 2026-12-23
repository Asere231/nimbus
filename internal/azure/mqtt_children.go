package azure

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/mqtt"
	"github.com/Asere231/nimbus/internal/sqlfilter"
)

// --- the children ------------------------------------------------------------------

var (
	mqttClientName   = regexp.MustCompile(`^[A-Za-z0-9:._-]{1,128}$`)
	mqttAttributeKey = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	mqttVariable     = regexp.MustCompile(`\$\{client\.(authenticationName|attributes\.[A-Za-z0-9_]+)(?:\|([^{}/+#|]*))?\}`)
)

func beforeMQTTClientPut(s *Server, t target, body, existing map[string]any) *armError {
	if !mqttClientName.MatchString(t.Name) {
		return badSubscription("%q is not a valid client name: 1 to 128 letters, digits, hyphens, colons, periods and underscores.", t.Name)
	}
	props := body["properties"].(map[string]any)
	was, _ := existing["properties"].(map[string]any)
	if was != nil {
		setDefault(props, "authenticationName", was["authenticationName"])
	}
	setDefault(props, "authenticationName", t.Name)
	name := str(props["authenticationName"])
	if name == "" || len(name) > 128 {
		return badSubscription("authenticationName must have 1 to 128 characters.")
	}
	if was != nil && was["authenticationName"] != name {
		return badSubscription("authenticationName cannot be changed after a client is made; it is %q.", str(was["authenticationName"]))
	}
	for _, c := range s.mqttChildren(t.ParentID, typeMQTTClient) {
		if !strings.EqualFold(c.ID, t.ID) && strings.EqualFold(str(resourceProps(c)["authenticationName"]), name) {
			return badSubscription("The authentication name %q is the client %s's. No two clients of a namespace can have the same, whatever its case.", name, entityName(c.Name))
		}
	}
	setDefault(props, "state", "Enabled")
	if st := str(props["state"]); !eq(st, "Enabled") && !eq(st, "Disabled") {
		return badSubscription("state must be Enabled or Disabled; got %q.", st)
	}
	auth, _ := props["clientCertificateAuthentication"].(map[string]any)
	scheme := strings.ToLower(str(auth["validationScheme"]))
	prints := asSlice(auth["allowedThumbprints"])
	switch _, field := certificateFields[scheme]; {
	case scheme == "thumbprintmatch":
		if len(prints) < 1 || len(prints) > 2 {
			return badSubscription("ThumbprintMatch needs 1 or 2 allowedThumbprints; got %d.", len(prints))
		}
	case !field:
		return badSubscription("clientCertificateAuthentication.validationScheme is required: SubjectMatchesAuthenticationName, DnsMatchesAuthenticationName, UriMatchesAuthenticationName, IpMatchesAuthenticationName, EmailMatchesAuthenticationName or ThumbprintMatch; got %q.", str(auth["validationScheme"]))
	case len(prints) > 0:
		return badSubscription("allowedThumbprints goes with ThumbprintMatch only.")
	}
	attrs, _ := props["attributes"].(map[string]any)
	for k, v := range attrs {
		ok := mqttAttributeKey.MatchString(k)
		switch x := v.(type) {
		case string:
		case float64:
			ok = ok && x == float64(int64(x))
		case []any:
			for _, one := range x {
				_, text := one.(string)
				ok = ok && text
			}
		default:
			ok = false
		}
		if !ok {
			return badSubscription("The attribute %q must have a name of letters, digits and underscores, and be a string, an integer or a list of strings.", k)
		}
	}
	if len(mustJSON(attrs)) >= maxAttributes {
		return badSubscription("A client's attributes must be smaller than 4 KB.")
	}
	return nil
}

func beforeMQTTGroupPut(s *Server, t target, body, _ map[string]any) *armError {
	if t.Name == allClients {
		return badSubscription("The client group $all, which has every client, cannot be changed.")
	}
	if aerr := badNamespaceName("client group", t.Name); aerr != nil {
		return aerr
	}
	n := 0
	for _, g := range s.mqttChildren(t.ParentID, typeMQTTClientGroup) {
		if g.Name != allClients && !strings.EqualFold(g.ID, t.ID) {
			n++
		}
	}
	if n >= maxClientGroups {
		return badSubscription("A namespace has at most %d client groups.", maxClientGroups)
	}
	q := str(body["properties"].(map[string]any)["query"])
	if _, err := sqlfilter.Parse(sqlfilter.ClientGroup, q); err != nil {
		return badSubscription("The query %q is not a client group's: %s.", q, err)
	}
	return nil
}

func beforeMQTTTopicSpacePut(_ *Server, t target, body, _ map[string]any) *armError {
	if aerr := badNamespaceName("topic space", t.Name); aerr != nil {
		return aerr
	}
	list := asSlice(body["properties"].(map[string]any)["topicTemplates"])
	if len(list) < 1 || len(list) > maxTemplates {
		return badSubscription("A topic space has 1 to %d topicTemplates; got %d.", maxTemplates, len(list))
	}
	for i, raw := range list {
		plain := mqttVariable.ReplaceAllString(str(raw), "x$2")
		if !mqtt.ValidFilter(plain) || strings.HasPrefix(plain, "$") || strings.Contains(plain, "${") {
			return badSubscription("topicTemplates[%d], %q, is not a topic template: an MQTT topic filter that does not start with $, with the variables ${client.authenticationName} and ${client.attributes.x}.", i, str(raw))
		}
	}
	return nil
}

func beforeMQTTBindingPut(s *Server, t target, body, _ map[string]any) *armError {
	if aerr := badNamespaceName("permission binding", t.Name); aerr != nil {
		return aerr
	}
	props := body["properties"].(map[string]any)
	if p := str(props["permission"]); !eq(p, "Publisher") && !eq(p, "Subscriber") {
		return badSubscription("permission must be Publisher or Subscriber; got %q.", p)
	}
	for key, typ := range map[string]string{"clientGroupName": "clientGroups", "topicSpaceName": "topicSpaces"} {
		name := str(props[key])
		if everyone := typ == "clientGroups" && name == allClients; name == "" || !everyone && !s.store.Exists(t.ParentID+"/"+typ+"/"+name) {
			return badSubscription("%s must name one of the namespace's %s; got %q.", key, typ, name)
		}
	}
	return nil
}

func beforeMQTTCAPut(_ *Server, t target, body, _ map[string]any) *armError {
	if aerr := badNamespaceName("CA certificate", t.Name); aerr != nil {
		return aerr
	}
	props := body["properties"].(map[string]any)
	cert, err := readCA(str(props["encodedCertificate"]))
	if err != nil {
		return badSubscription("encodedCertificate: %s.", err)
	}
	props["issueTimeInUtc"], props["expiryTimeInUtc"] = cert.NotBefore.UTC().Format(time.RFC3339), cert.NotAfter.UTC().Format(time.RFC3339)
	return nil
}

func readCA(text string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("it must be one certificate in PEM form, from -----BEGIN CERTIFICATE----- to -----END CERTIFICATE-----")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	if !cert.IsCA {
		return nil, fmt.Errorf("%s is not a certificate authority's certificate, so it cannot have signed a client's", cert.Subject)
	}
	return cert, nil
}

func (s *Server) mqttChildren(nsID, typ string) []*core.Resource {
	return s.store.List(func(r *core.Resource) bool { return eq(r.Type, typ) && strings.EqualFold(r.ParentID, nsID) })
}
