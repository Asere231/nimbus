package aws

import (
	"strings"
	"testing"
)

func filterOf(t *testing.T, pattern string) ([]map[string]any, error) {
	t.Helper()
	c := &filterCriteria{}
	c.Filters = append(c.Filters, struct {
		Pattern string `json:"Pattern"`
	}{pattern})
	return c.compile()
}

func TestFilterPatterns(t *testing.T) {
	event := `{"eventName":"INSERT","n":300,"gone":null,"empty":"","dynamodb":{"NewImage":{
		"city":{"S":"New York"},"orgs":{"L":[{"S":"Sales"},{"S":"Support"}]}}},"items":[{"a":"1","b":"1"},{"a":"2","b":"2"}]}`
	for pattern, want := range map[string]bool{
		`{"eventName":["INSERT"]}`:                                              true,
		`{"eventName":["insert"]}`:                                              false,
		`{"eventName":[{"equals-ignore-case":"insert"}]}`:                       true,
		`{"eventName":["REMOVE","INSERT"]}`:                                     true,
		`{"eventName":["INSERT"],"n":[1]}`:                                      false,
		`{"n":[300]}`:                                                           true,
		`{"n":[300.0]}`:                                                         false,
		`{"n":["300"]}`:                                                         false,
		`{"n":[{"numeric":[">",10,"<=",300]}]}`:                                 true,
		`{"n":[{"numeric":["<",300]}]}`:                                         false,
		`{"eventName":[{"numeric":["=",1]}]}`:                                   false,
		`{"gone":[null]}`:                                                       true,
		`{"empty":[""]}`:                                                        true,
		`{"eventName":[{"prefix":"IN"}]}`:                                       true,
		`{"eventName":[{"suffix":"RT"}]}`:                                       true,
		`{"eventName":[{"suffix":"IN"}]}`:                                       false,
		`{"eventName":[{"anything-but":["INSERT"]}]}`:                           false,
		`{"eventName":[{"anything-but":"REMOVE"}]}`:                             true,
		`{"absent":[{"anything-but":"REMOVE"}]}`:                                false,
		`{"absent":[{"exists":false}]}`:                                         true,
		`{"absent":{"deeper":[{"exists":false}]}}`:                              true,
		`{"eventName":[{"exists":true}]}`:                                       true,
		`{"dynamodb":{"NewImage":{"city":{"S":["New York","Boston"]}}}}`:        true,
		`{"dynamodb":{"NewImage":{"orgs":[{"exists":true}]}}}`:                  false,
		`{"dynamodb":{"NewImage":{"orgs":{"L":{"S":[{"exists":true}]}}}}}`:      true,
		`{"dynamodb":{"NewImage":{"orgs":{"L":{"S":["Support"]}}}}}`:            true,
		`{"items":{"a":["1"],"b":["1"]}}`:                                       true,
		`{"items":{"a":["1"],"b":["2"]}}`:                                       false,
		`{"$or":[{"eventName":["REMOVE"]},{"n":[300]}]}`:                        true,
		`{"$or":[{"eventName":["REMOVE"]},{"n":[1]}]}`:                          false,
		`{"eventName":["REMOVE"],"$or":[{"eventName":["INSERT"]},{"n":[300]}]}`: false,
	} {
		p, err := filterOf(t, pattern)
		if err != nil {
			t.Errorf("%s: %v", pattern, err)
			continue
		}
		if got := matchesFilters(p, exactJSON([]byte(event))); got != want {
			t.Errorf("%s matched %v, want %v", pattern, got, want)
		}
	}
	if !matchesFilters(nil, nil) {
		t.Error("no filter at all must match everything")
	}
}

func TestAFilterThatCannotBeEvaluatedIsRefused(t *testing.T) {
	for pattern, want := range map[string]string{
		`[1]`: "JSON object", `{}`: "matches nothing", `{"a":"b"}`: "must be a list", `{"a":[]}`: "matches nothing",
		`{"a":[["b"]]}`: "another list", `{"a":[{"cidr":"10.0.0.0/8"}]}`: "cidr", `{"a":[{"exists":"yes"}]}`: "exists",
		`{"a":[{"prefix":1}]}`: "string", `{"a":[{"numeric":["~",1]}]}`: "numeric", `{"a":[{"numeric":[">"]}]}`: "numeric",
		`{"$or":[{"a":["b"]}]}`: "$or", `{"a":[{"prefix":"x","suffix":"y"}]}`: "one operator",
	} {
		if _, err := filterOf(t, pattern); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want something about %q", pattern, err, want)
		}
	}
}
