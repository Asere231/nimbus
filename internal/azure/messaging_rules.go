package azure

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// SHARED ACCESS POLICIES of Service Bus, Event Hubs and Relay: an
// authorizationRules child of a namespace or of one entity, with two keys and
// the rights Send, Listen and Manage. A client shows a token signed with one,
//
//	SharedAccessSignature sr={url}&sig={base64}&se={unix time}&skn={rule}
//
// where sig is HMAC-SHA256, keyed with the TEXT of the key and not what it
// decodes to, over the sr as it is written, a newline and se (Microsoft's
// "Access control with Shared Access Signatures", read 2026-12-23). The key is
// one Nimbus issued, so the token is really checked.

const rootManageRule = "RootManageSharedAccessKey"

// messagingEntityTypes are the children of a namespace that clients address
// and that have rules of their own.
var messagingEntityTypes = map[string][]string{
	strings.ToLower(typeServiceBus): {"queues", "topics"},
	strings.ToLower(typeEventHubs):  {"eventhubs"},
	strings.ToLower(typeRelay):      {"hybridConnections"},
}

func (s *Server) registerMessagingRules(ns string) {
	h := Hook{BeforePut: beforeMessagingRulePut, CreateStatus: 200, DeleteStatus: 200, SkipSpecDefaults: true}
	root := h
	root.BeforeDelete = func(s *Server, t target) *armError {
		if eq(t.Name, rootManageRule) { // as Microsoft's list of the provider's operations says
			return badRequest("The default namespace authorization rule, %s, cannot be deleted.", rootManageRule)
		}
		return nil
	}
	s.registerHook(ns+"/authorizationRules", root)
	for _, child := range messagingEntityTypes[strings.ToLower(ns)] {
		s.registerHook(ns+"/"+child+"/authorizationRules", h)
	}
}

func beforeMessagingRulePut(s *Server, t target, body, existing map[string]any) *armError {
	props := body["properties"].(map[string]any)
	has := map[string]bool{}
	for _, r := range asSlice(props["rights"]) {
		switch strings.ToLower(str(r)) {
		case "send", "listen", "manage":
			has[strings.ToLower(str(r))] = true
		default:
			return badRequest("%q is not a right: they are Send, Listen and Manage.", str(r))
		}
	}
	if len(has) == 0 {
		return badRequest("An authorization rule needs at least one right.")
	}
	if has["manage"] && !(has["send"] && has["listen"]) {
		return badRequest("Manage includes Send and Listen, so the rule needs all three rights.")
	}
	carryKeyGenerations(body, existing)
	return nil
}

// addRootRule stores the policy every namespace is made with.
func (s *Server) addRootRule(t target) {
	id := t.ID + "/authorizationRules/" + rootManageRule
	if s.store.Exists(id) {
		return
	}
	typ := t.Type + "/authorizationRules"
	raw, _ := json.Marshal(map[string]any{"id": id, "name": rootManageRule, "type": typ,
		"properties": map[string]any{"rights": []string{"Listen", "Manage", "Send"}}})
	s.store.Put(&core.Resource{ID: id, Name: rootManageRule, Type: typ, Cloud: "azure", ParentID: t.ID, Body: raw})
}

func messagingRuleKeys(rule *core.Resource) [2]string {
	var b map[string]any
	_ = json.Unmarshal(rule.Body, &b)
	gens, _ := b["nimbusKeyGeneration"].(map[string]any)
	var out [2]string
	for i, name := range []string{"primarykey", "secondarykey"} {
		label := "messaging-" + name
		if g, _ := gens[name].(float64); g > 0 {
			label = fmt.Sprintf("%s/%d", label, int(g))
		}
		out[i] = workspaceKey(rule.ID, label)
	}
	return out
}

// messagingKeysAction answers listKeys and regenerateKeys on a rule.
func (s *Server) messagingKeysAction(t target, body map[string]any) (int, any, bool) {
	if !eq(t.Action, "listKeys") && !eq(t.Action, "regenerateKeys") {
		return 0, nil, false
	}
	rule, err := s.store.Get(t.ID)
	if err != nil || !strings.HasSuffix(strings.ToLower(rule.Type), "/authorizationrules") {
		return 0, nil, false
	}
	ns, entity := s.ruleHome(rule)
	if ns == nil {
		return 0, nil, false
	}
	if eq(t.Action, "regenerateKeys") {
		which := strings.ToLower(str(body["keyType"]))
		if which != "primarykey" && which != "secondarykey" {
			return 400, armErrorBody("BadRequest", fmt.Sprintf("keyType must be PrimaryKey or SecondaryKey; got %q.", str(body["keyType"]))), true
		}
		if str(body["key"]) != "" {
			return 400, armErrorBody("BadRequest", "Nimbus makes a rule's keys itself, so regenerateKeys with a key of your own is refused."), true
		}
		_ = s.store.Update(t.ID, func(b map[string]any) error {
			gens, _ := b["nimbusKeyGeneration"].(map[string]any)
			if gens == nil {
				gens = map[string]any{}
			}
			g, _ := gens[which].(float64)
			gens[which] = g + 1
			b["nimbusKeyGeneration"] = gens
			return nil
		})
		if rule, err = s.store.Get(t.ID); err != nil {
			return 0, nil, false
		}
	}
	keys := messagingRuleKeys(rule)
	text := func(key string) string {
		c := fmt.Sprintf("Endpoint=sb://%s/;SharedAccessKeyName=%s;SharedAccessKey=%s", s.messagingEndpoint(ns), rule.Name, key)
		if entity != "" {
			c += ";EntityPath=" + entity
		}
		return c
	}
	return 200, map[string]any{"keyName": rule.Name, "primaryKey": keys[0], "secondaryKey": keys[1],
		"primaryConnectionString": text(keys[0]), "secondaryConnectionString": text(keys[1])}, true
}

// messagingEndpoint is the address in a connection string. Service Bus and
// Event Hubs are reached on AMQP's own port, which their SDKs use whatever is
// written; it is written when Nimbus was started with another. A Relay client
// speaks HTTPS and is told Nimbus's port.
func (s *Server) messagingEndpoint(ns *core.Resource) string {
	host := strings.ToLower(ns.Name) + "." + MessagingSuffix
	if eq(ns.Type, typeRelay) {
		return withPort(host, s.cfg.PublicURL)
	}
	if p := s.amqpPort(); p != defaultAMQPPort {
		host += ":" + strconv.Itoa(p)
	}
	return host
}

// ruleHome is a rule's namespace and, for an entity's rule, the entity's name.
func (s *Server) ruleHome(rule *core.Resource) (*core.Resource, string) {
	parent, err := s.store.Get(rule.ParentID)
	if err != nil {
		return nil, ""
	}
	if isMessagingNamespace(parent.Type) {
		return parent, ""
	}
	ns, err := s.store.Get(parent.ParentID)
	if err != nil || !isMessagingNamespace(ns.Type) {
		return nil, ""
	}
	return ns, entityName(parent.Name)
}

// entityName is a queue's, topic's or hub's name as clients write it: ARM has
// a ~ where the name has a slash.
func entityName(armName string) string { return strings.ReplaceAll(armName, "~", "/") }

// messagingEntity finds the entity a path begins with, and what follows it.
func (s *Server) messagingEntity(ns *core.Resource, path string) (*core.Resource, string) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for n := len(parts); n > 0; n-- {
		name := strings.Join(parts[:n], "~")
		if name == "" {
			continue
		}
		for _, typ := range messagingEntityTypes[strings.ToLower(ns.Type)] {
			if res, err := s.store.Get(ns.ID + "/" + typ + "/" + name); err == nil {
				return res, strings.Join(parts[n:], "/")
			}
		}
	}
	return nil, ""
}

// busGrant is what one credential allows.
type busGrant struct {
	path         string // lower case; "" is the whole namespace
	send, listen bool
	manage       bool
	until        time.Time // zero: no end
	// oid is a Microsoft Entra principal, whose roles decide instead of
	// the rights above.
	oid string
}

func (g busGrant) covers(path string, now time.Time) bool {
	path = strings.ToLower(path)
	return (g.until.IsZero() || now.Before(g.until)) && (g.path == "" || g.path == path || strings.HasPrefix(path, g.path+"/"))
}

func ruleGrant(rule *core.Resource, path string) busGrant {
	g := busGrant{path: strings.ToLower(path)}
	for _, r := range asSlice(resourceProps(rule)["rights"]) {
		switch strings.ToLower(str(r)) {
		case "send":
			g.send = true
		case "listen":
			g.listen = true
		case "manage":
			g.manage = true
		}
	}
	return g
}

// rulesNamed are the rules of a name that a token for a path may be signed
// with: the entity's own and the namespace's.
func (s *Server) rulesNamed(ns *core.Resource, name, path string) []*core.Resource {
	var out []*core.Resource
	if entity, _ := s.messagingEntity(ns, path); entity != nil {
		if r, err := s.store.Get(entity.ID + "/authorizationRules/" + name); err == nil {
			out = append(out, r)
		}
	}
	if r, err := s.store.Get(ns.ID + "/authorizationRules/" + name); err == nil {
		out = append(out, r)
	}
	return out
}

// resourcePath is the entity a URI names: "" for the namespace itself.
func resourcePath(uri string) (host, path string) {
	if _, rest, ok := strings.Cut(uri, "://"); ok {
		uri = rest
	}
	host, path, _ = strings.Cut(uri, "/")
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	return host, strings.Trim(path, "/")
}

// localAuthOff is why no key of a namespace is accepted, or "".
func localAuthOff(ns *core.Resource) string {
	if off, _ := resourceProps(ns)["disableLocalAuth"].(bool); off {
		return "disableLocalAuth is true on " + ns.Name + ", so a shared access key or signature is not accepted; use a Microsoft Entra token."
	}
	return ""
}

// checkSharedAccess reads a SharedAccessSignature for a namespace. The text is
// why it is refused.
func (s *Server) checkSharedAccess(ns *core.Resource, token string, now time.Time) (busGrant, string) {
	if why := localAuthOff(ns); why != "" {
		return busGrant{}, why
	}
	scheme, rest, _ := strings.Cut(strings.TrimSpace(token), " ")
	if !eq(scheme, "SharedAccessSignature") {
		return busGrant{}, "The token is not a SharedAccessSignature."
	}
	// Split by hand: what is signed is sr as it was written.
	f := map[string]string{}
	for _, kv := range strings.Split(rest, "&") {
		k, v, _ := strings.Cut(kv, "=")
		f[k] = v
	}
	sr, err := url.QueryUnescape(f["sr"])
	sig, err2 := url.QueryUnescape(f["sig"])
	name, err3 := url.QueryUnescape(f["skn"])
	se, err4 := strconv.ParseInt(f["se"], 10, 64)
	if err != nil || err2 != nil || err3 != nil || err4 != nil || sr == "" || sig == "" || name == "" {
		return busGrant{}, "The SharedAccessSignature is malformed: it needs sr, sig, se and skn."
	}
	until := time.Unix(se, 0)
	if !now.Before(until) {
		return busGrant{}, "ExpiredToken: The token is expired. Expiration time: '" + until.UTC().Format(time.RFC3339) + "'."
	}
	host, path := resourcePath(sr)
	if !strings.EqualFold(hostOnly(host), ns.Name+"."+MessagingSuffix) {
		return busGrant{}, "InvalidAudience: The authorization header contains a token signed for " + host + ", which is not this namespace."
	}
	for _, rule := range s.rulesNamed(ns, name, path) {
		for _, key := range messagingRuleKeys(rule) {
			mac := hmac.New(sha256.New, []byte(key))
			_, _ = mac.Write([]byte(f["sr"] + "\n" + f["se"]))
			if subtle.ConstantTimeCompare([]byte(base64.StdEncoding.EncodeToString(mac.Sum(nil))), []byte(sig)) == 1 {
				g := ruleGrant(rule, path)
				g.until = until
				return g, ""
			}
		}
	}
	return busGrant{}, "InvalidSignature: The token has an invalid signature, or " + name + " is not a rule of this namespace or of the entity it is for."
}

// checkRuleKey is a login with a rule's name and key, SASL PLAIN's.
func (s *Server) checkRuleKey(ns *core.Resource, name, key string) (busGrant, bool) {
	if localAuthOff(ns) != "" {
		return busGrant{}, false
	}
	for _, rule := range s.store.List(func(r *core.Resource) bool {
		return strings.EqualFold(r.Name, name) && strings.HasSuffix(strings.ToLower(r.Type), "/authorizationrules") &&
			strings.HasPrefix(strings.ToLower(r.ID), strings.ToLower(ns.ID)+"/")
	}) {
		for _, k := range messagingRuleKeys(rule) {
			if subtle.ConstantTimeCompare([]byte(k), []byte(key)) == 1 {
				_, entity := s.ruleHome(rule)
				return ruleGrant(rule, entity), true
			}
		}
	}
	return busGrant{}, false
}
