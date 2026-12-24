package gcp

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	pubsubProject = "/v1/projects/nimbus-local/"
	oneSub        = "projects/nimbus-local/subscriptions/s"
)

func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// withSub makes the topic t and the subscription s of it.
func withSub(t *testing.T, s *Server, settings string) {
	t.Helper()
	if !s.store.Exists(s.topicName("t")) {
		must(t, s, "PUT", pubsubProject+"topics/t", `{}`)
	}
	must(t, s, "PUT", "/v1/"+oneSub, `{"topic":"projects/nimbus-local/topics/t"`+settings+`}`)
}

// publishText publishes texts, "key:text" with an ordering key.
func publishText(t *testing.T, s *Server, texts ...string) {
	t.Helper()
	for _, text := range texts {
		key, body, keyed := strings.Cut(text, ":")
		if !keyed {
			key, body = "", text
		}
		must(t, s, "POST", pubsubProject+"topics/t:publish", `{"messages":[{"data":"`+b64(body)+`","orderingKey":"`+key+`","attributes":{"text":"`+body+`"}}]}`)
	}
}

type delivery struct {
	text, ack string
}

func take(t *testing.T, s *Server, sub string, max int) []delivery {
	t.Helper()
	var out []delivery
	for _, raw := range must(t, s, "POST", "/v1/"+sub+":pull", fmt.Sprintf(`{"maxMessages":%d}`, max))["receivedMessages"].([]any) {
		text, _ := base64.StdEncoding.DecodeString(str(mapOf(mapOf(raw)["message"])["data"]))
		out = append(out, delivery{string(text), str(mapOf(raw)["ackId"])})
	}
	return out
}

func texts(ds []delivery) string {
	var out []string
	for _, d := range ds {
		out = append(out, d.text)
	}
	return strings.Join(out, " ")
}

func ack(t *testing.T, s *Server, d delivery) {
	t.Helper()
	must(t, s, "POST", "/v1/"+oneSub+":acknowledge", `{"ackIds":["`+d.ack+`"]}`)
}

func nack(t *testing.T, s *Server, d delivery) {
	t.Helper()
	must(t, s, "POST", "/v1/"+oneSub+":modifyAckDeadline", `{"ackIds":["`+d.ack+`"],"ackDeadlineSeconds":0}`)
}

// age makes what a queue holds look published that long ago.
func age(s *Server, name string, by time.Duration) {
	s.messages.mu.Lock()
	defer s.messages.mu.Unlock()
	for _, q := range s.messages.bySub[name] {
		q.msg.PublishTime = q.published().Add(-by).Format("2006-01-02T15:04:05.000Z")
	}
}

func TestFilters(t *testing.T) {
	attrs := map[string]string{"name": "com", "iana.org/language_tag": "en", "a-b": "1", "みん": "x", "q": `a"b`}
	for filter, want := range map[string]bool{
		`attributes:name`: true, `NOT attributes:name`: false, `attributes:other`: false, `attributes.name = "com"`: true, `attributes.name = "COM"`: false, `attributes.name != "com"`: false,
		`attributes.other != "com"`: true, `attributes.other = ""`: false, `hasPrefix(attributes.name, "co")`: true, `hasPrefix(attributes.name, "om")`: false, `hasPrefix(attributes.other, "")`: false,
		`NOT hasPrefix(attributes.name, "co")`: false, `attributes."iana.org/language_tag" = "en"`: true, `attributes:"iana.org/language_tag" AND NOT attributes.name = "com"`: false,
		`attributes:"iana.org/language_tag" AND (attributes.name = "net" OR attributes.name = "com")`: true, `attributes.name = "com" AND -attributes:"iana.org/language_tag"`: false,
		`attributes.q = "a\"b"`: true, `attributes:x OR attributes:y OR attributes:name`: true, `attributes:name AND attributes:x AND attributes:name`: false, `attributes.a-b="1"`: true, `attributes:"\u307F\u3093"`: true, `NOT (attributes:x OR attributes:y)`: true, `NOT NOT attributes:name`: true,
	} {
		f, why := parseMessageFilter(filter)
		if why != "" || f.matches(attrs) != want {
			t.Errorf("%s: %v, %q", filter, f.matches(attrs), why)
		}
	}
	for _, bad := range []string{
		`"com" = attributes.name`, `attributes.name = attributes.website`, `attributes:\u307F`, `attributes:"a" AND attributes:b OR attributes:c`, `attributes.name = "com" AND ("net" OR "org")`,
		`attributes.name = com`, `attributes.name`, `attributes`, `attributes:`, `attributes:=`, `attributes.name > "a"`, `attributes:a attributes:b`, `(attributes:a`, `attributes:a)`, `attributes:a AND`, `NOT`, `data = "x"`,
		`hasPrefix(attributes.name)`, `hasPrefix(attributes.name, x)`, `hasPrefix(attributes.name, "a"`, `hasPrefix(attributes:name, "a")`, `hasPrefix("a", "a")`, `attributes.name = "a`, `attributes.name = "\q"`, `attributes:a and attributes:b`, ` `, `attributes:` + strings.Repeat("a", 250),
	} {
		if _, why := parseMessageFilter(bad); why == "" {
			t.Errorf("%s was read", bad)
		}
	}
}

func TestAFilterDecides(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, `,"filter":"attributes.text = \"yes\""`)
	publishText(t, s, "no", "yes", "no")
	if got := texts(take(t, s, oneSub, 10)); got != "yes" {
		t.Errorf("delivered %q", got)
	}
	if code, body := gcpAs(t, s, "", "PUT", pubsubProject+"subscriptions/bad", `{"topic":"projects/nimbus-local/topics/t","filter":"attributes.a > 1"}`); code != 400 || !strings.Contains(body, "Invalid filter") {
		t.Errorf("a filter that cannot be read: %d %s", code, body)
	}
}

func TestOrderedDelivery(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, `,"enableMessageOrdering":true`)
	publishText(t, s, "a:1", "a:2", "b:3", "a:4", "5", "6")
	if got := texts(take(t, s, oneSub, 1)); got != "1" {
		t.Fatalf("first: %q", got)
	}
	rest := take(t, s, oneSub, 10)
	if texts(rest) != "3 5 6" {
		t.Errorf("while 1 is held: %q", texts(rest))
	}
	s = newTestServer(t)
	withSub(t, s, `,"enableMessageOrdering":true`)
	publishText(t, s, "a:1", "a:2", "a:3", "b:4")
	got := take(t, s, oneSub, 10)
	if texts(got) != "1 2 3 4" {
		t.Fatalf("all: %q", texts(got))
	}
	// 2 comes again, and 3 with it although it was acknowledged. Not 1.
	ack(t, s, got[0])
	ack(t, s, got[2])
	nack(t, s, got[1])
	again := take(t, s, oneSub, 10)
	if texts(again) != "2 3" {
		t.Errorf("after 2 was refused: %q", texts(again))
	}
	ack(t, s, got[2]) // the old delivery of 3 says nothing about the new one
	nack(t, s, again[0])
	if got := texts(take(t, s, oneSub, 1)); got != "2" {
		t.Errorf("one at a time: %q", got)
	}
	if got := texts(take(t, s, oneSub, 10)); got != "" {
		t.Errorf("3 overtook 2: %q", got)
	}

	// Messages with no key do not wait for each other.
	s = newTestServer(t)
	withSub(t, s, `,"enableMessageOrdering":true`)
	publishText(t, s, "1", "2")
	got = take(t, s, oneSub, 2)
	nack(t, s, got[0])
	if again := texts(take(t, s, oneSub, 2)); again != "1" {
		t.Errorf("after one with no key was refused: %q", again)
	}

	// Without ordering a key is only a label.
	s = newTestServer(t)
	withSub(t, s, "")
	publishText(t, s, "a:1", "a:2")
	first := take(t, s, oneSub, 1)
	if texts(first) != "1" || texts(take(t, s, oneSub, 1)) != "2" {
		t.Error("an unordered subscription waits")
	}
	ack(t, s, first[0])
	if n := s.messages.depth(oneSub); n != 1 {
		t.Errorf("%d are left", n)
	}
}

func TestRetryBackoff(t *testing.T) {
	p := leasePolicy{minBackoff: 10 * time.Second, maxBackoff: 45 * time.Second}
	for n, want := range map[int]time.Duration{1: 10, 2: 20, 3: 40, 4: 45, 900: 45} {
		if got := p.backoff(n); got != want*time.Second {
			t.Errorf("after %d: %v", n, got)
		}
	}
	if got := policyOf(map[string]any{"retryPolicy": map[string]any{}}); got.minBackoff != 10*time.Second || got.maxBackoff != 600*time.Second {
		t.Errorf("the defaults: %v", got)
	}
	s := newTestServer(t)
	withSub(t, s, `,"retryPolicy":{"minimumBackoff":"0.3s","maximumBackoff":"600s"}`)
	publishText(t, s, "x", "y")
	nack(t, s, take(t, s, oneSub, 1)[0])
	if got := texts(take(t, s, oneSub, 10)); got != "y" {
		t.Errorf("straight after a refusal: %q", got)
	}
	until(t, "x comes again", func() bool { return texts(take(t, s, oneSub, 10)) == "x" })
}

func TestALeaseRunsOut(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, `,"enableExactlyOnceDelivery":true,"deadLetterPolicy":{"deadLetterTopic":"projects/nimbus-local/topics/t"}`)
	publishText(t, s, "x", "y")
	got := take(t, s, oneSub, 1)
	expire := func() {
		s.messages.mu.Lock()
		for _, q := range s.messages.bySub[oneSub] {
			if !q.leaseUntil.IsZero() {
				q.leaseUntil = time.Now().Add(-time.Second)
			}
		}
		s.messages.mu.Unlock()
	}
	expire()
	for verb, body := range map[string]string{"acknowledge": `{"ackIds":["` + got[0].ack + `"]}`, "modifyAckDeadline": `{"ackIds":["` + got[0].ack + `"],"ackDeadlineSeconds":20}`} {
		if code, _ := gcpAs(t, s, "", "POST", "/v1/"+oneSub+":"+verb, body); code != 400 {
			t.Errorf("exactly once, %s with an id that ran out: %d", verb, code)
		}
	}
	doc := must(t, s, "POST", "/v1/"+oneSub+":pull", `{"maxMessages":1}`)["receivedMessages"].([]any)
	if mapOf(doc[0])["deliveryAttempt"] != 2.0 {
		t.Errorf("delivered again: %v", doc)
	}
	must(t, s, "POST", "/v1/"+oneSub+":modifyAckDeadline", `{"ackIds":["`+str(mapOf(doc[0])["ackId"])+`"],"ackDeadlineSeconds":600}`)
	s.messages.mu.Lock()
	if left := time.Until(s.messages.bySub[oneSub][0].leaseUntil); left < 590*time.Second {
		t.Errorf("extended to %v", left)
	}
	s.messages.mu.Unlock()
	ack(t, s, delivery{ack: str(mapOf(doc[0])["ackId"])})
	if n := s.messages.depth(oneSub); n != 1 {
		t.Errorf("%d are left", n)
	}
	// Without exactly-once a late id is no error, and it still counts.
	must(t, s, "PATCH", "/v1/"+oneSub, `{"subscription":{},"updateMask":"enableExactlyOnceDelivery"}`)
	got = take(t, s, oneSub, 1)
	expire()
	ack(t, s, got[0])
	ack(t, s, got[0])
	if n := s.messages.depth(oneSub); n != 0 {
		t.Errorf("%d are left after a late acknowledgement", n)
	}
}

func TestRetention(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, `,"messageRetentionDuration":"600s"`)
	publishText(t, s, "old")
	age(s, oneSub, 11*time.Minute)
	publishText(t, s, "new")
	if got := texts(take(t, s, oneSub, 10)); got != "new" {
		t.Errorf("kept %q", got)
	}
	age(s, oneSub, 11*time.Minute)
	s.sweepPubSub(time.Now())
	s.messages.mu.Lock()
	defer s.messages.mu.Unlock()
	if n := len(s.messages.bySub[oneSub]); n != 0 {
		t.Errorf("the sweep left %d", n)
	}
}

func TestSeekToATime(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, `,"retainAckedMessages":true,"filter":"NOT attributes.text = \"skip\""`)
	publishText(t, s, "1", "2")
	age(s, oneSub, time.Hour)
	publishText(t, s, "skip", "3")
	for _, d := range take(t, s, oneSub, 10) {
		ack(t, s, d)
	}
	if texts(take(t, s, oneSub, 10)) != "" || s.messages.depth(oneSub) != 0 {
		t.Fatal("acknowledged messages are delivered")
	}
	seek := func(to string) string {
		must(t, s, "POST", "/v1/"+oneSub+":seek", to)
		return texts(take(t, s, oneSub, 10))
	}
	at := func(d time.Duration) string {
		return `{"time":"` + time.Now().Add(d).UTC().Format(time.RFC3339Nano) + `"}`
	}
	for _, c := range []struct {
		to, want string
	}{{at(-2 * time.Hour), "1 2 3"}, {at(-time.Minute), "3"}, {at(time.Hour), ""}, {at(-2 * time.Hour), "1 2 3"}} {
		if got := seek(c.to); got != c.want {
			t.Errorf("%s: %q, want %q", c.to, got, c.want)
		}
	}
	// With no retention of its own the topic's log is what is left.
	s = newTestServer(t)
	must(t, s, "PUT", pubsubProject+"topics/t", `{"messageRetentionDuration":"3600s"}`)
	publishText(t, s, "before", "skip")
	withSub(t, s, `,"filter":"NOT attributes.text = \"skip\""`)
	publishText(t, s, "after")
	ack(t, s, take(t, s, oneSub, 1)[0])
	if doc := must(t, s, "GET", "/v1/"+oneSub, ""); doc["topicMessageRetentionDuration"] != "3600s" {
		t.Errorf("the subscription: %v", doc)
	}
	if got := seek(at(-time.Minute)); got != "before after" {
		t.Errorf("from the topic's log: %q", got)
	}
	age(s, s.topicName("t"), 2*time.Hour)
	must(t, s, "POST", "/v1/"+oneSub+":seek", at(time.Hour))
	s.sweepPubSub(time.Now())
	if got := seek(at(-3 * time.Hour)); got != "" {
		t.Errorf("after the log's time: %q", got)
	}
	publishText(t, s, "x")
	must(t, s, "PATCH", pubsubProject+"topics/t", `{"topic":{},"updateMask":"messageRetentionDuration"}`)
	publishText(t, s, "x")
	s.sweepPubSub(time.Now())
	if n := s.messages.depth(s.topicName("t")); n != 0 {
		t.Errorf("a topic that keeps nothing has %d", n)
	}
	// Nimbus sends nothing itself for a pull subscription.
	publishText(t, s, "still")
	must(t, s, "POST", "/v1/"+oneSub+":seek", at(-time.Minute))
	until(t, "no worker runs", func() bool { s.pushMu.Lock(); defer s.pushMu.Unlock(); return len(s.pushers) == 0 })
	s.messages.mu.Lock()
	for _, q := range s.messages.bySub[oneSub] {
		if q.deliveries != 0 {
			t.Errorf("%q was delivered by nobody's asking", q.msg.Data)
		}
	}
	s.messages.mu.Unlock()
	for _, bad := range []string{`{}`, `{"time":"soon"}`} {
		if code, _ := gcpAs(t, s, "", "POST", "/v1/"+oneSub+":seek", bad); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
}

func TestSnapshots(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, "")
	const snap = pubsubProject + "snapshots/n"
	publishText(t, s, "1", "2", "3")
	ack(t, s, take(t, s, oneSub, 1)[0])
	doc := must(t, s, "PUT", snap, `{"subscription":"`+oneSub+`","labels":{"a":"b"}}`)
	if expires, _ := parsedTime(doc["expireTime"]); doc["topic"] != "projects/nimbus-local/topics/t" || time.Until(expires) < 7*day-time.Minute || time.Until(expires) > 7*day {
		t.Errorf("the snapshot: %v", doc)
	}
	publishText(t, s, "4")
	for _, d := range take(t, s, oneSub, 10) {
		ack(t, s, d)
	}
	publishText(t, s, "5")
	must(t, s, "PUT", pubsubProject+"subscriptions/late", `{"topic":"projects/nimbus-local/topics/t","filter":"NOT attributes.text = \"3\""}`)
	for sub, want := range map[string]string{oneSub: "2 3 4 5", "projects/nimbus-local/subscriptions/late": "2 4 5"} {
		must(t, s, "POST", "/v1/"+sub+":seek", `{"snapshot":"projects/nimbus-local/snapshots/n"}`)
		if got := texts(take(t, s, sub, 10)); got != want {
			t.Errorf("%s at the snapshot: %q, want %q", sub, got, want)
		}
	}
	// What was acknowledged when it was taken is acknowledged again.
	must(t, s, "PUT", pubsubProject+"subscriptions/keep", `{"topic":"projects/nimbus-local/topics/t"}`)
	must(t, s, "PUT", pubsubProject+"snapshots/empty", `{"subscription":"projects/nimbus-local/subscriptions/keep"}`)
	must(t, s, "POST", "/v1/"+oneSub+":seek", `{"snapshot":"projects/nimbus-local/snapshots/empty"}`)
	if n := s.messages.depth(oneSub); n != 0 {
		t.Errorf("at a snapshot of nothing: %d", n)
	}

	names := func(path, field string) string {
		var out []string
		for _, v := range must(t, s, "GET", pubsubProject+path, "")[field].([]any) {
			if m := mapOf(v); m != nil {
				v = m["name"]
			}
			out = append(out, lastSegment(str(v)))
		}
		return strings.Join(out, " ")
	}
	if a, b, c := names("snapshots", "snapshots"), names("topics/t/snapshots", "snapshots"), names("topics/t/subscriptions", "subscriptions"); a != "empty n" || b != "empty n" || c != "keep late s" {
		t.Errorf("lists: %q %q %q", a, b, c)
	}
	page := must(t, s, "GET", pubsubProject+"subscriptions?pageSize=2", "")
	if len(page["subscriptions"].([]any)) != 2 || names("subscriptions?pageToken="+str(page["nextPageToken"]), "subscriptions") != "s" {
		t.Errorf("pages: %v", page)
	}
	at := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if doc := must(t, s, "PATCH", snap, `{"snapshot":{"expireTime":"`+at+`"},"updateMask":"expireTime"}`); doc["expireTime"] != at || mapOf(doc["labels"])["a"] != "b" {
		t.Errorf("patched: %v", doc)
	}
	must(t, s, "PUT", pubsubProject+"topics/u", `{}`)
	must(t, s, "PUT", pubsubProject+"subscriptions/u", `{"topic":"projects/nimbus-local/topics/u"}`)
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"PUT", "snapshots/n", `{"subscription":"` + oneSub + `"}`, 409}, {"PUT", "snapshots/z", `{"subscription":"projects/nimbus-local/subscriptions/none"}`, 404},
		{"POST", "subscriptions/u:seek", `{"snapshot":"projects/nimbus-local/snapshots/n"}`, 400}, {"POST", "subscriptions/s:seek", `{"snapshot":"projects/nimbus-local/snapshots/none"}`, 404},
		{"PATCH", "snapshots/n", `{"snapshot":{"expireTime":"soon"},"updateMask":"expireTime"}`, 400}, {"PATCH", "snapshots/n", `{"snapshot":{"topic":"x"},"updateMask":"topic"}`, 400}, {"GET", "topics/none/subscriptions", ``, 404}, {"GET", "subscriptions?pageSize=x", ``, 400},
	} {
		if code, body := gcpAs(t, s, "", c.method, pubsubProject+c.path, c.body); code != c.want {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	s.sweepPubSub(time.Now().Add(59 * time.Minute))
	must(t, s, "GET", snap, "")
	s.sweepPubSub(time.Now().Add(61 * time.Minute))
	if code, _ := gcpAs(t, s, "", "GET", snap, ""); code != 404 || s.messages.depth(s.snapshotName("n")) != 0 {
		t.Errorf("after its time: %d", code)
	}
	// Its topic can go before it does, and an old backlog makes a short life.
	must(t, s, "DELETE", pubsubProject+"topics/t", "")
	if doc := must(t, s, "GET", pubsubProject+"snapshots/empty", ""); doc["topic"] != deletedTopic {
		t.Errorf("without its topic: %v", doc)
	}
	if code, _ := gcpAs(t, s, "", "PUT", pubsubProject+"snapshots/z", `{"subscription":"`+oneSub+`"}`); code != 400 {
		t.Errorf("a snapshot with no topic: %d", code)
	}
	must(t, s, "POST", pubsubProject+"topics/u:publish", `{"messages":[{"data":"eA=="}]}`)
	const u = "projects/nimbus-local/subscriptions/u"
	age(s, u, 7*day-90*time.Minute)
	if expires, _ := parsedTime(must(t, s, "PUT", pubsubProject+"snapshots/u", `{"subscription":"`+u+`"}`)["expireTime"]); time.Until(expires) > 91*time.Minute {
		t.Errorf("of an old backlog it expires %v", expires)
	}
	age(s, u, time.Hour)
	must(t, s, "PATCH", pubsubProject+"subscriptions/u", `{"subscription":{"messageRetentionDuration":"864000s"},"updateMask":"messageRetentionDuration"}`)
	if code, body := gcpAs(t, s, "", "PUT", pubsubProject+"snapshots/u2", `{"subscription":"`+u+`"}`); code != 400 || !strings.Contains(body, "FAILED_PRECONDITION") {
		t.Errorf("of one that is too old: %d %s", code, body)
	}
}

func TestDetach(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, "")
	publishText(t, s, "x")
	must(t, s, "POST", "/v1/"+oneSub+":detach", "")
	publishText(t, s, "y")
	if doc := must(t, s, "GET", "/v1/"+oneSub, ""); doc["detached"] != true || s.messages.depth(oneSub) != 0 {
		t.Errorf("detached: %v, %d left", doc, s.messages.depth(oneSub))
	}
	for _, verb := range []string{"pull", "seek"} {
		if code, body := gcpAs(t, s, "", "POST", "/v1/"+oneSub+":"+verb, `{"maxMessages":1,"time":"2100-01-01T00:00:00Z"}`); code != 400 || !strings.Contains(body, "FAILED_PRECONDITION") {
			t.Errorf("%s: %d %s", verb, code, body)
		}
	}
	if code, _ := gcpAs(t, s, "", "PUT", pubsubProject+"snapshots/n", `{"subscription":"`+oneSub+`"}`); code != 400 {
		t.Errorf("a snapshot of it: %d", code)
	}
	if got := must(t, s, "GET", pubsubProject+"topics/t/subscriptions", "")["subscriptions"].([]any); len(got) != 0 {
		t.Errorf("the topic still lists it: %v", got)
	}
}

func TestSettingsPubSubRefuses(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, `,"ackDeadlineSeconds":0,"expirationPolicy":{},"bigqueryConfig":null,"retryPolicy":null,"cloudStorageConfig":{},"messageTransforms":[],"detached":true`)
	if doc := must(t, s, "GET", "/v1/"+oneSub, ""); doc["ackDeadlineSeconds"] != 10.0 || doc["state"] != "ACTIVE" || doc["detached"] != nil || doc["messageRetentionDuration"] != "604800s" {
		t.Errorf("the defaults: %v", doc)
	}
	for _, bad := range []string{
		`"ackDeadlineSeconds":9`, `"ackDeadlineSeconds":601`, `"messageRetentionDuration":"599s"`, `"messageRetentionDuration":"2678401s"`, `"messageRetentionDuration":"1h"`, `"expirationPolicy":{"ttl":"86399s"}`, `"expirationPolicy":{"ttl":"86400s"}`, `"expirationPolicy":{"ttl":"x"}`,
		`"retryPolicy":{"minimumBackoff":"601s"}`, `"retryPolicy":{"maximumBackoff":"-1s"}`, `"retryPolicy":{"maximumBackoff":"700s"}`, `"retryPolicy":{"minimumBackoff":"20s","maximumBackoff":"10s"}`, `"bigqueryConfig":{"table":"x"}`, `"cloudStorageConfig":{"bucket":"b"}`, `"bigtableConfig":{"table":"x"}`, `"messageTransforms":[{}]`,
		`"deadLetterPolicy":{"deadLetterTopic":"projects/nimbus-local/topics/t","maxDeliveryAttempts":4}`, `"deadLetterPolicy":{"deadLetterTopic":"projects/nimbus-local/topics/t","maxDeliveryAttempts":101}`, `"deadLetterPolicy":{"deadLetterTopic":"projects/nimbus-local/topics/none"}`,
		`"pushConfig":{"pushEndpoint":"ftp://x"}`, `"pushConfig":{"pushEndpoint":"http://localhost/","oidcToken":{}}`, `"pushConfig":{"pushEndpoint":"http://localhost/","noWrapper":{},"pubsubWrapper":{}}`,
	} {
		code, body := gcpAs(t, s, "", "PUT", pubsubProject+"subscriptions/bad", `{"topic":"projects/nimbus-local/topics/t",`+bad+`}`)
		if code != 400 && !(code == 404 && strings.Contains(bad, "none")) {
			t.Errorf("a subscription with %s: %d %s", bad, code, body)
		}
		field, _, _ := strings.Cut(strings.TrimPrefix(bad, `"`), `"`)
		if code, _ := gcpAs(t, s, "", "PATCH", "/v1/"+oneSub, `{"subscription":{`+bad+`},"updateMask":"`+field+`"}`); code != 400 && code != 404 {
			t.Errorf("an update to %s: %d", bad, code)
		}
	}
	for _, bad := range []string{`"schemaSettings":{"schema":"x"}`, `"ingestionDataSourceSettings":{"cloudStorage":{}}`, `"messageTransforms":[{}]`, `"messageRetentionDuration":"1s"`, `"kmsKeyName":"x"`} {
		if code, _ := gcpAs(t, s, "", "PUT", pubsubProject+"topics/bad", `{`+bad+`}`); code != 400 {
			t.Errorf("a topic with %s: %d", bad, code)
		}
		field, _, _ := strings.Cut(strings.TrimPrefix(bad, `"`), `"`)
		if code, _ := gcpAs(t, s, "", "PATCH", pubsubProject+"topics/t", `{"topic":{`+bad+`},"updateMask":"`+field+`"}`); code != 400 {
			t.Errorf("an update to a topic with %s: %d", bad, code)
		}
	}
	long := strings.Repeat("a", 1025)
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprintf(`"k%d":"v"`, i)
	}
	for _, bad := range []string{
		``, `{}`, `{"data":"%"}`, `{"attributes":{"a":1}}`, `{"attributes":{"":"x"}}`, `{"attributes":{"a":"` + long + `"}}`, `{"attributes":{"` + long[:257] + `":"x"}}`, `{"attributes":{` + strings.Join(many, ",") + `}}`,
		`{"data":"eA==","orderingKey":"` + long + `"}`, `{"data":"eA==","orderingKey":"a"},{"data":"eA==","orderingKey":"b"}`, `{"data":"eA=="},{}`, `1`,
		strings.TrimSuffix(strings.Repeat(`{"data":"eA=="},`, 1001), ","),
	} {
		if code, body := gcpAs(t, s, "", "POST", pubsubProject+"topics/t:publish", `{"messages":[`+bad+`]}`); code != 400 {
			t.Errorf("publishing %.60s: %d %.200s", bad, code, body)
		}
	}
	if n := s.messages.depth(oneSub); n != 0 {
		t.Errorf("a refused request published %d", n)
	}
	for _, c := range [][2]string{{"pull", `{}`}, {"pull", `{"maxMessages":0}`}, {"acknowledge", `{}`}, {"modifyAckDeadline", `{"ackIds":["x"],"ackDeadlineSeconds":601}`}, {"modifyAckDeadline", `{"ackIds":["x"],"ackDeadlineSeconds":-1}`}, {"modifyAckDeadline", `{}`}, {"modifyPushConfig", `{"pushConfig":{"pushEndpoint":"x"}}`}} {
		if code, _ := gcpAs(t, s, "", "POST", "/v1/"+oneSub+":"+c[0], c[1]); code != 400 {
			t.Errorf("%s %s: %d", c[0], c[1], code)
		}
	}
	for _, body := range []string{`{"subscription":{"labels":{}}}`, `{"subscription":{"filter":"attributes:a"},"updateMask":"filter"}`, `{"subscription":{"topic":"x"},"updateMask":"topic"}`} {
		if code, _ := gcpAs(t, s, "", "PATCH", "/v1/"+oneSub, body); code != 400 {
			t.Errorf("updating with %s: %d", body, code)
		}
	}
}

// --- push -------------------------------------------------------------------

type pushed struct {
	header http.Header
	body   string
}

// endpoint answers pushes with what status says, and keeps them.
func endpoint(t *testing.T, status func(n int) int) (url string, got func() []pushed) {
	t.Helper()
	var mu sync.Mutex
	var all []pushed
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		all = append(all, pushed{r.Header, string(body)})
		n := len(all)
		mu.Unlock()
		if code := status(n); code == http.StatusFound {
			http.Redirect(w, r, "http://example.com/", code)
		} else {
			w.WriteHeader(code)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/hook", func() []pushed { mu.Lock(); defer mu.Unlock(); return append([]pushed{}, all...) }
}

func TestAPushIsTriedUntilItIsTaken(t *testing.T) {
	s := newTestServer(t)
	url, got := endpoint(t, func(n int) int {
		return map[int]int{1: 500, 2: 404, 3: 302, 4: 206, 5: 503}[n] | map[bool]int{true: 204}[n > 5]
	})
	withSub(t, s, `,"pushConfig":{"pushEndpoint":"`+url+`"},"deadLetterPolicy":{"deadLetterTopic":"projects/nimbus-local/topics/t","maxDeliveryAttempts":50}`)
	publishText(t, s, "x")
	until(t, "it is taken", func() bool { return s.messages.depth(oneSub) == 0 })
	all := got()
	if len(all) != 6 || !strings.Contains(all[5].body, `"deliveryAttempt":6`) || !strings.Contains(all[0].body, `"message_id"`) || !strings.Contains(all[0].body, `"publish_time"`) || !strings.Contains(all[0].body, `"text":"x"`) {
		t.Errorf("%d pushes: %v", len(all), all)
	}
	until(t, "the worker ends", func() bool { s.pushMu.Lock(); defer s.pushMu.Unlock(); return len(s.pushers) == 0 })
	publishText(t, s, "y")
	until(t, "another message starts it again", func() bool { return len(got()) == 7 })
}

func TestAMessageForADeadEndpointIsKept(t *testing.T) {
	s := newTestServer(t)
	withSub(t, s, `,"pushConfig":{"pushEndpoint":"http://192.0.2.1/hook"}`)
	body, _ := s.loadPubSub("subscriptions", "s")
	if _, err := s.push(oneSub, body, queued{}, time.Second); err == nil || !strings.Contains(err.Error(), "192.0.2.1") || strings.Contains(err.Error(), "Post") {
		t.Errorf("an endpoint off this machine: %v", err)
	}
	publishText(t, s, "x")
	until(t, "it is refused a few times", func() bool {
		s.messages.mu.Lock()
		defer s.messages.mu.Unlock()
		return s.messages.bySub[oneSub][0].deliveries > 3
	})
	// It waits longer each time: 100 ms, 200, 400.
	tries := func() int {
		s.messages.mu.Lock()
		defer s.messages.mu.Unlock()
		return s.messages.bySub[oneSub][0].deliveries
	}
	before := tries()
	time.Sleep(500 * time.Millisecond)
	if n := tries() - before; n > 2 {
		t.Errorf("tried %d times in half a second", n)
	}
	// Changed to a pull subscription, it is there to pull.
	must(t, s, "POST", "/v1/"+oneSub+":modifyPushConfig", `{"pushConfig":{}}`)
	until(t, "it can be pulled", func() bool { return texts(take(t, s, oneSub, 1)) == "x" })
	// And a push endpoint takes over what waits.
	url, got := endpoint(t, func(int) int { return 200 })
	must(t, s, "POST", pubsubProject+"topics/t:publish", `{"messages":[{"data":"eQ=="}]}`)
	must(t, s, "PATCH", "/v1/"+oneSub, `{"subscription":{"pushConfig":{"pushEndpoint":"`+url+`"}},"updateMask":"pushConfig"}`)
	until(t, "what waited is pushed", func() bool { return len(got()) == 1 })
}

func TestAPushWaitsForItsRetryPolicy(t *testing.T) {
	s := newTestServer(t)
	url, got := endpoint(t, func(n int) int { return map[bool]int{true: 500, false: 200}[n == 1] })
	withSub(t, s, `,"retryPolicy":{"minimumBackoff":"0.6s"},"pushConfig":{"pushEndpoint":"`+url+`"}`)
	publishText(t, s, "x")
	until(t, "a push", func() bool { return len(got()) == 1 })
	time.Sleep(300 * time.Millisecond)
	if len(got()) != 1 {
		t.Error("tried again before the policy's backoff")
	}
	until(t, "it is tried again", func() bool { return len(got()) == 2 })
}

func TestABarePush(t *testing.T) {
	s := newTestServer(t)
	url, got := endpoint(t, func(int) int { return 200 })
	must(t, s, "PUT", pubsubProject+"topics/other", `{}`)
	withSub(t, s, `,"pushConfig":{"pushEndpoint":"`+url+`","noWrapper":{"writeMetadata":true}},"deadLetterPolicy":{"deadLetterTopic":"projects/nimbus-local/topics/t"}`)
	must(t, s, "POST", pubsubProject+"topics/other:publish", `{"messages":[{"data":"+/8="}]}`)
	const publish = `{"messages":[{"data":"aGVsbG8=","orderingKey":"k","attributes":{"Content-Type":"text/plain","a b":"x","c":"line\nbreak"}}]}`
	must(t, s, "POST", pubsubProject+"topics/t:publish", publish)
	until(t, "a push", func() bool { return len(got()) == 1 })
	h := got()[0].header
	if got()[0].body != "hello" || h.Get("Content-Type") != "text/plain" || h.Get("X-Goog-Pubsub-Subscription-Name") != oneSub || h.Get("X-Goog-Pubsub-Message-Id") == "" || h.Get("X-Goog-Pubsub-Publish-Time") == "" || h.Get("X-Goog-Pubsub-Ordering-Key") != "k" || h.Get("X-Goog-Pubsub-Delivery-Attempt") != "1" {
		t.Errorf("with its metadata: %v", got()[0])
	}
	must(t, s, "POST", "/v1/"+oneSub+":modifyPushConfig", `{"pushConfig":{"pushEndpoint":"`+url+`","noWrapper":{}}}`)
	must(t, s, "POST", pubsubProject+"topics/t:publish", publish)
	until(t, "a push", func() bool { return len(got()) == 2 })
	if h := got()[1].header; got()[1].body != "hello" || h.Get("X-Goog-Pubsub-Message-Id") != "" || h.Get("Content-Type") != "" {
		t.Errorf("without: %v", got()[1])
	}
}

func TestOrderedPushes(t *testing.T) {
	s := newTestServer(t)
	url, got := endpoint(t, func(n int) int {
		if n == 2 {
			return 500
		}
		return 200
	})
	withSub(t, s, `,"enableMessageOrdering":true,"pushConfig":{"pushEndpoint":"`+url+`","noWrapper":{}}`)
	publishText(t, s, "k:1", "k:2", "k:3", "k:4")
	until(t, "all are taken", func() bool { return s.messages.depth(oneSub) == 0 })
	var order []string
	for _, p := range got() {
		order = append(order, p.body)
	}
	if o := strings.Join(order, " "); o != "1 2 2 3 4" {
		t.Errorf("pushed %s", o)
	}
}

func TestAPushWithAnIDToken(t *testing.T) {
	s := newEnforcingServerWithKey(t)
	url, got := endpoint(t, func(int) int { return 200 })
	account := str(must(t, s, "POST", "/v1/projects/nimbus-local/serviceAccounts", `{"accountId":"pusher"}`)["email"])
	push := func(audience string) string {
		return `{"topic":"projects/nimbus-local/topics/t","pushConfig":{"pushEndpoint":"` + url + `","oidcToken":{"serviceAccountEmail":"` + account + `"` + audience + `}}}`
	}
	must(t, s, "PUT", pubsubProject+"topics/t", `{}`)
	setProject(t, s, `{"role":"roles/pubsub.editor","members":["`+appMember+`"]}`)
	for method, path := range map[string]string{"PUT": "/v1/" + oneSub, "POST": "/v1/" + oneSub + ":modifyPushConfig"} {
		if code, body := gcpAs(t, s, appMember, method, path, push("")); method == "PUT" && (code != 403 || !strings.Contains(body, "iam.serviceAccounts.actAs")) {
			t.Errorf("%s without actAs: %d %s", method, code, body)
		}
	}
	agent := `{"role":"roles/iam.serviceAccountTokenCreator","members":["serviceAccount:` + pubsubAgent() + `"]}`
	setProject(t, s, `{"role":"roles/pubsub.editor","members":["`+appMember+`"]}`, `{"role":"roles/iam.serviceAccountUser","members":["`+appMember+`"]}`)
	if code, body := gcpAs(t, s, appMember, "PUT", "/v1/"+oneSub, push("")); code != 200 {
		t.Fatalf("with it: %d %s", code, body)
	}
	publishText(t, s, "x")
	until(t, "Pub/Sub may not make the token", func() bool {
		s.messages.mu.Lock()
		defer s.messages.mu.Unlock()
		q := s.messages.bySub[oneSub]
		return len(q) == 1 && q[0].deliveries > 1
	})
	if len(got()) != 0 {
		t.Error("pushed without a token")
	}
	setProject(t, s, agent)
	until(t, "a push", func() bool { return len(got()) == 1 })
	check := func(i int, want string) {
		t.Helper()
		token, _ := strings.CutPrefix(got()[i].header.Get("Authorization"), "Bearer ")
		email, why := s.verifyIDToken(token, func(aud string) bool { return aud == want })
		if email != account {
			t.Errorf("the token names %q: %s", email, why)
		}
	}
	check(0, url)
	must(t, s, "POST", "/v1/"+oneSub+":modifyPushConfig", push(`,"audience":"me"`))
	publishText(t, s, "y")
	until(t, "a push", func() bool { return len(got()) == 2 })
	check(1, "me")
}

func TestPubSubsAgentNeedsAccess(t *testing.T) {
	s := newEnforcingServer(t, "")
	must(t, s, "PUT", pubsubProject+"topics/dead", `{}`)
	must(t, s, "PUT", pubsubProject+"subscriptions/dead", `{"topic":"projects/nimbus-local/topics/dead"}`)
	withSub(t, s, `,"deadLetterPolicy":{"deadLetterTopic":"projects/nimbus-local/topics/dead"}`)
	publishText(t, s, "x")
	spend := func(n int) (out string) {
		for i := 0; i < n; i++ {
			got := take(t, s, oneSub, 1)
			out = texts(got)
			for _, d := range got {
				nack(t, s, d)
			}
		}
		return out
	}
	grant := func(on, role string) {
		must(t, s, "POST", pubsubProject+on+":setIamPolicy", `{"policy":{"bindings":[{"role":"`+role+`","members":["serviceAccount:`+pubsubAgent()+`"]}]}}`)
	}
	if spend(7) != "x" {
		t.Error("forwarded without access")
	}
	grant("topics/dead", "roles/pubsub.publisher")
	if spend(1) != "x" {
		t.Error("forwarded without access to the subscription")
	}
	grant("subscriptions/s", "roles/pubsub.subscriber")
	if spend(1) != "" || s.messages.depth("projects/nimbus-local/subscriptions/dead") != 1 {
		t.Error("not forwarded with access")
	}
	// Whoever sets the policy must be able to publish there too.
	setProject(t, s, `{"role":"roles/pubsub.subscriber","members":["`+appMember+`"]}`)
	must(t, s, "POST", pubsubProject+"subscriptions/s:setIamPolicy", `{"policy":{"bindings":[{"role":"roles/pubsub.editor","members":["`+appMember+`"]}]}}`)
	if code, body := gcpAs(t, s, appMember, "PATCH", "/v1/"+oneSub, `{"subscription":{"deadLetterPolicy":{"deadLetterTopic":"projects/nimbus-local/topics/dead"}},"updateMask":"deadLetterPolicy"}`); code != 403 || !strings.Contains(body, "pubsub.topics.publish") {
		t.Errorf("setting it: %d %s", code, body)
	}
	must(t, s, "PUT", pubsubProject+"snapshots/n", `{"subscription":"`+oneSub+`"}`)
	seek := `{"snapshot":"projects/nimbus-local/snapshots/n"}`
	setProject(t, s)
	if code, body := gcpAs(t, s, appMember, "POST", "/v1/"+oneSub+":seek", seek); code != 403 || !strings.Contains(body, "pubsub.snapshots.seek") {
		t.Errorf("seeking to a snapshot with a role on the subscription: %d %s", code, body)
	}
	must(t, s, "POST", pubsubProject+"snapshots/n:setIamPolicy", `{"policy":{"bindings":[{"role":"roles/pubsub.subscriber","members":["`+appMember+`"]}]}}`)
	if code, body := gcpAs(t, s, appMember, "POST", "/v1/"+oneSub+":seek", seek); code != 200 || strings.TrimSpace(body) != "{}" {
		t.Errorf("and with one on the snapshot: %d %s", code, body)
	}
	if code, body := gcpAs(t, s, appMember, "GET", pubsubProject+"topics/t/subscriptions", ""); code != 403 || !strings.Contains(body, "pubsub.topics.get") {
		t.Errorf("listing a topic's subscriptions: %d %s", code, body)
	}
	if code, _ := gcpAs(t, s, appMember, "POST", "/v1/"+oneSub+":detach", ""); code != 403 {
		t.Errorf("detaching with a role on the subscription: %d", code)
	}
	must(t, s, "POST", pubsubProject+"topics/t:setIamPolicy", `{"policy":{"bindings":[{"role":"roles/pubsub.editor","members":["`+appMember+`"]}]}}`)
	if code, body := gcpAs(t, s, appMember, "POST", "/v1/"+oneSub+":detach", ""); code != 200 {
		t.Errorf("detaching with a role on the topic: %d %s", code, body)
	}
}

func TestATopicWithACloudKMSKey(t *testing.T) {
	s := newTestServer(t)
	withKey(t, s, "")
	must(t, s, "PUT", pubsubProject+"topics/t", `{"kmsKeyName":"`+kmsK+`"}`)
	withSub(t, s, "")
	publishText(t, s, "x")
	must(t, s, "PATCH", "/v1/"+kmsK+"/cryptoKeyVersions/1?updateMask=state", `{"state":"DISABLED"}`)
	for path, body := range map[string]string{"topics/t:publish": `{"messages":[{"data":"eA=="}]}`, "subscriptions/s:pull": `{"maxMessages":1}`} {
		if code, body := gcpAs(t, s, "", "POST", pubsubProject+path, body); code != 400 || !strings.Contains(body, "Cloud KMS key") {
			t.Errorf("%s with the key disabled: %d %s", path, code, body)
		}
	}
	body, _ := s.loadPubSub("subscriptions", "s")
	body["pushConfig"] = map[string]any{"pushEndpoint": "http://127.0.0.1:1/"}
	if _, err := s.push(oneSub, body, queued{}, time.Second); err == nil || !strings.Contains(err.Error(), "Cloud KMS key") {
		t.Errorf("a push with the key disabled: %v", err)
	}
	must(t, s, "PATCH", "/v1/"+kmsK+"/cryptoKeyVersions/1?updateMask=state", `{"state":"ENABLED"}`)
	if got := texts(take(t, s, oneSub, 1)); got != "x" {
		t.Errorf("enabled again: %q", got)
	}
}

func TestPubSubSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	s := persistentGCP(t, dir)
	must(t, s, "PUT", pubsubProject+"topics/t", `{"messageRetentionDuration":"3600s"}`)
	withSub(t, s, `,"retainAckedMessages":true`)
	publishText(t, s, "1", "2", "3")
	ack(t, s, take(t, s, oneSub, 1)[0])
	must(t, s, "PUT", pubsubProject+"snapshots/n", `{"subscription":"`+oneSub+`"}`)
	must(t, s, "PUT", pubsubProject+"subscriptions/push", `{"topic":"projects/nimbus-local/topics/t","pushConfig":{"pushEndpoint":"http://127.0.0.1:1/"}}`)
	publishText(t, s, "4")
	last := s.messages.seq.Load()
	s.pushStop()
	s.pushing.Wait()
	s.messages.flush()

	s = persistentGCP(t, dir)
	s.messages.load(s.store)
	if s.messages.seq.Load() <= last {
		t.Error("message numbers are used again")
	}
	if got := texts(take(t, s, oneSub, 10)); got != "2 3 4" {
		t.Errorf("what waited: %q", got)
	}
	publishText(t, s, "5")
	must(t, s, "POST", "/v1/"+oneSub+":seek", `{"snapshot":"projects/nimbus-local/snapshots/n"}`)
	if got := texts(take(t, s, oneSub, 10)); got != "2 3 4 5" {
		t.Errorf("at the snapshot: %q", got)
	}
	must(t, s, "POST", "/v1/"+oneSub+":seek", `{"time":"2000-01-01T00:00:00Z"}`)
	if got := texts(take(t, s, oneSub, 10)); got != "1 2 3 4 5" {
		t.Errorf("from the beginning: %q", got)
	}
	url, got := endpoint(t, func(int) int { return 200 })
	if err := s.store.Update("projects/nimbus-local/subscriptions/push", func(b map[string]any) error {
		b["pushConfig"] = map[string]any{"pushEndpoint": url}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stop := s.Start()
	defer stop()
	until(t, "a restart sends what waited", func() bool { return len(got()) == 2 })
	s.pushStop()
	s.pushing.Wait()
}
