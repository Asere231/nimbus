package azure

import "strings"

// Event Grid topics: the ARM resource. Its endpoint and access keys are
// what a configuration passes along -- spec-only, the endpoint was never
// filled and listKeys was the generic empty answer, so the NovaBank function
// app's EVENTGRID_TOPIC_ENDPOINT came out as an empty string while the apply
// reported success. Publishing to the endpoint is eventgrid_topics.go.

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
	// one before it. Carries our port, as every Azure data plane here does.
	props["endpoint"] = "https://" + strings.ToLower(t.Name) + "." + topicRegionLabel(body) + "." + s.eventGridSuffix() + "/api/events"
	// A regenerated key outlives a re-apply of the topic.
	if g, ok := existing["nimbusKeyGeneration"]; ok {
		body["nimbusKeyGeneration"] = g
	}
	return nil
}
