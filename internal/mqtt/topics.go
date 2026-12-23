package mqtt

import "strings"

// ValidTopic is a name a message may be published to.
func ValidTopic(t string) bool {
	return t != "" && len(t) <= 1<<16-1 && !strings.ContainsAny(t, "+#\x00")
}

// Publishable is a topic clients may use: "Topics that start with $ are
// reserved for internal use."
func Publishable(t string) bool { return ValidTopic(t) && t[0] != '$' }

// ValidFilter is a subscription's filter, without $share.
func ValidFilter(f string) bool {
	if f == "" || strings.ContainsRune(f, 0) {
		return false
	}
	segs := strings.Split(f, "/")
	for i, s := range segs {
		if s == "#" && i != len(segs)-1 || len(s) > 1 && strings.ContainsAny(s, "+#") {
			return false
		}
	}
	return true
}

// SplitShare takes $share/{group}/ off a filter. ok is false for one that
// starts so and is malformed.
func SplitShare(f string) (group, filter string, ok bool) {
	rest, shared := strings.CutPrefix(f, "$share/")
	if !shared {
		return "", f, true
	}
	group, filter, found := strings.Cut(rest, "/")
	return group, filter, found && group != "" && !strings.ContainsAny(group, "+#")
}

// Matches reports whether a filter takes a topic. A wildcard at the start does
// not take a topic that begins with $.
func Matches(filter, topic string) bool {
	if strings.HasPrefix(topic, "$") && !strings.HasPrefix(filter, "$") {
		return false
	}
	return Covers(filter, topic)
}

// Covers reports whether every topic the filter b takes is one a takes too. b
// may be a plain topic.
func Covers(a, b string) bool {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	for i, s := range as {
		if s == "#" {
			return true // the parent level included
		}
		if i == len(bs) || bs[i] == "#" || s != "+" && s != bs[i] {
			return false
		}
	}
	if len(bs) == len(as) {
		return true
	}
	return false
}
