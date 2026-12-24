package aws

import (
	"strings"
	"testing"
)

// The examples are CloudWatch's own, from its filter pattern syntax page.
func TestTheDocumentedRegularExpressions(t *testing.T) {
	for _, c := range []struct{ pattern, yes, no string }{
		{`%^[hc]at%`, "hat trick", "a hat"},
		{`%[hc]at$%`, "a cat", "cat nap"},
		{`%colou?r%`, "color", "colr"},
		{`%[abcx-z]%`, "y", "d"},
		{`%^a{3,5}$%`, "aaaa", "aa"},
		{`%^a{,2}$%`, "aa", "aaa"},
		{`%^a{2,}$%`, "aaa", "a"},
		{`%gray|grey%`, "grey", "gry"},
		{`%^starting|^initializing|^shutting down%`, "shutting down", "skipping initializing"},
		{`%abcc|ab[^c]$%`, "aba", "aac"},
		{`%\[.\]%`, "x [@] y", "[]"},
		{`%10\.10\.0\.1%`, "10.10.0.1", "10010,051"},
		{`%10.10.0.1%`, "10010,051", "10.10"},
		{`%ab*c%`, "ac", "ab"},
		{`%ab+c%`, "abbc", "ac"},
		{`%^\d\D$%`, "4x", "44"},
		{`%^\s\S$%`, " x", "\rx"},
		{`%^[\s]$%`, "\t", "\r"},
		{`%^\w\W$%`, "_!", "ab"},
		{`%\x28\x3A%`, "(:", "()"},
		{`%AUTHORIZED%`, "[ERROR 401] UNAUTHORIZED REQUEST", "authorized"},
		{`{ $.eventType = %Trail% }`, `{"eventType":"UpdateTrail"}`, `{"eventType":"x"}`},
		{`{ $.eventType != %Trail% }`, `{"eventType":"x"}`, `{"eventType":"UpdateTrail"}`},
		{`{ $.code = %^4[0-9]{2}$% }`, `{"code":404}`, `{"code":500}`},
		{`{ $.arrayKey[*] = %val.{2}% }`, `{"arrayKey":["a","value"]}`, `{"arrayKey":["a","val"]}`},
		{`{ $.* = %111\.111\.111\.1[0-9]{1,2}% }`, `{"sourceIPAddress":"111.111.111.111"}`, `{"a":{"b":"111.111.111.111"}}`},
		{`[ip=%127\.0\.0\.[1-9]%, user]`, "127.0.0.4 bob", "127.0.1.4 bob"},
		{`[a = %^x{1,2}$%, b = %y%]`, "xx y", "xxx y"},
		{`[lvl, date, time, method, url=%/service/resource/[0-9]+$%, response_time]`,
			"INFO 09/25/2014 12:00:00 GET /service/resource/67 1200", "INFO 09/25/2014 12:00:00 GET /service/resource/67/part 1200"},
	} {
		if !matchesPattern(t, c.pattern, c.yes) {
			t.Errorf("%s did not match %q", c.pattern, c.yes)
		}
		if matchesPattern(t, c.pattern, c.no) {
			t.Errorf("%s matched %q", c.pattern, c.no)
		}
	}
}

// Go would take most of these. CloudWatch would not, or does not say.
func TestARegularExpressionCloudWatchWouldRefuse(t *testing.T) {
	for pattern, want := range map[string]string{
		`%a(b|c)%`: "parentheses", `%something!%`: "does not support", `%é%`: "multi-byte", `%a*?%`: "two quantifiers",
		`%\bERR%`: `\b`, `%\(%`: `\(`, `%[[:alpha:]]%`: "character class", `%[]a]%`: "empty character class",
		`%[a%`: "unclosed", `%a{x}%`: "number", `%a{,}%`: "number", `%a{2%`: "unclosed", `%\x8%`: "hexadecimal", `%\xff%`: "ASCII",
		`%a\%`: `lone`, `%%`: "empty", `%a`: "alone", `%a% b`: "alone", `ERROR ?%a%`: "combined", `%*a%`: "parse",
		`{ $.a > %1% }`: "= or !=", `{ $.a = %1 }`: "unclosed", `{ $.a = %1% || $.b = %2% || $.c = %3% }`: "at most 2",
	} {
		if _, err := parseLogFilter(pattern); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want something about %q", pattern, err, want)
		}
	}
}

// A class may hold nothing but an escaped bracket or caret.
func TestARegularExpressionClassOfOneEscapedCharacter(t *testing.T) {
	for pattern, holds := range map[string]string{`%a[\[]b%`: "a[b", `%a[\^]b%`: "a^b", `%a[\[^]b%`: "a^b", `%a[\]]b%`: "a]b"} {
		m, err := parseLogFilter(pattern)
		if err != nil || !m.matches(holds) || m.matches("axb") {
			t.Errorf("%s: %v", pattern, err)
		}
	}
	for _, pattern := range []string{`%a[]%`, `%a[^]%`} {
		if _, err := parseLogFilter(pattern); err == nil || !strings.Contains(err.Error(), "empty character class") {
			t.Errorf("%s: %v", pattern, err)
		}
	}
}

func TestAWildcardSelectorIsMetByAnyValue(t *testing.T) {
	const message = `{"a":"x","n":5,"list":[{"k":"1"},{"k":"2"}],"empty":[],"deep":{"b":null}}`
	for pattern, want := range map[string]bool{
		`{ $.* = "x" }`: true, `{ $.* = "y" }`: false, `{ $.* > 4 }`: true, `{ $.* > 5 }`: false,
		`{ $.list[*].k = "2" }`: true, `{ $.list[*].k = "3" }`: false, `{ $.deep.* IS NULL }`: true,
		`{ $.empty[*] NOT EXISTS }`: true, `{ $.list[*] NOT EXISTS }`: false, `{ $.a[*] = "x" }`: false,
		`{ $.* = "x" && $.list[*].k = "1" && $.deep.* IS NULL }`: true,
		`{ $.a = 5% }`: false, // a percent sign inside a word begins nothing
	} {
		if got := matchesPattern(t, pattern, message); got != want {
			t.Errorf("%s matched %v, want %v", pattern, got, want)
		}
	}
	for pattern, want := range map[string]string{
		`{ $.*.* = 1 }`: "more than one wildcard", `{ $.a[*].b[*] = 1 }`: "more than one wildcard", `{ $.ab* = 1 }`: "whole name",
		`{ $.* = 1 || $.a[*] = 1 || $.b[*] = 1 || $.c[*] = 1 }`: "three",
	} {
		if _, err := parseLogFilter(pattern); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want something about %q", pattern, err, want)
		}
	}
}

func TestALogGroupsClassDecidesWhatCanBeRead(t *testing.T) {
	s := newLogsTestServer(t)
	for _, body := range []string{`{"logGroupName":"g","logGroupClass":"CHEAP"}`, `{"logGroupName":"g","logGroupClass":"DELIVERY"}`,
		`{"logGroupName":"g","kmsKeyId":"arn:aws:kms:us-east-1:1:key/k"}`} {
		if rec, _ := logs(t, s, "CreateLogGroup", body); rec.Code != 400 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	mustLogs(t, s, "CreateLogGroup", `{"logGroupName":"plain"}`)
	mustLogs(t, s, "CreateLogGroup", `{"logGroupName":"cheap","logGroupClass":"INFREQUENT_ACCESS"}`)
	doc := mustLogs(t, s, "DescribeLogGroups", `{}`)
	classes := map[string]string{}
	for _, g := range doc["logGroups"].([]any) {
		classes[str(objMap(g)["logGroupName"])] = str(objMap(g)["logGroupClass"])
	}
	if classes["plain"] != "STANDARD" || classes["cheap"] != "INFREQUENT_ACCESS" {
		t.Errorf("classes %v", classes)
	}
	mustLogs(t, s, "FilterLogEvents", `{"logGroupName":"plain"}`)
	if rec, _ := logs(t, s, "FilterLogEvents", `{"logGroupName":"cheap"}`); rec.Code != 400 {
		t.Errorf("events of a cheap group were read: %d", rec.Code)
	}
}
