package azure

import "strings"

// Event Grid topics. Modelled, not run: nothing delivers events. What this
// makes true is that azurerm reads back the two things a configuration
// passes along -- the topic's endpoint and its access keys. Spec-only, the
// endpoint was never filled and listKeys was the generic empty answer, so
// the NovaBank function app's EVENTGRID_TOPIC_ENDPOINT came out as an
// empty string while the apply reported success.

// EventGridSuffix is the DNS suffix of a topic's endpoint. Real Azure's is
// {topic}.{region}-1.eventgrid.azure.net/api/events.
const EventGridSuffix = "eventgrid.nimbus.localhost"

const typeEventGridTopic = "Microsoft.EventGrid/topics"

func registerEventGridHooks(s *Server) {
	s.registerHook(typeEventGridTopic, Hook{BeforePut: beforeEventGridTopicPut})
}

func beforeEventGridTopicPut(s *Server, t target, body, existing map[string]any) *armError {
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}
	// Derived from the name and region, so a read never disagrees with the
	// one before it.
	region := strings.ToLower(strings.ReplaceAll(str(body["location"]), " ", ""))
	props["endpoint"] = "https://" + strings.ToLower(t.Name) + "." + region + "-1." + EventGridSuffix + "/api/events"
	return nil
}

// eventGridAction answers listKeys on a topic with two keys derived from
// its id: azurerm stores primary_access_key and compares it on every
// refresh.
func (s *Server) eventGridAction(t target) (any, bool) {
	if !eq(t.Action, "listKeys") {
		return nil, false
	}
	res, err := s.store.Get(t.ID)
	if err != nil || !eq(res.Type, typeEventGridTopic) {
		return nil, false
	}
	return map[string]any{
		"key1": workspaceKey(res.ID, "eventgrid-key1"),
		"key2": workspaceKey(res.ID, "eventgrid-key2"),
	}, true
}
