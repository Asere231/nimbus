package aws

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

type anyListing struct {
	EncodingType, NextContinuationToken, NextMarker, NextKeyMarker, NextVersionIdMarker string
	IsTruncated                                                                         bool
	KeyCount                                                                            int
	Contents, Version, DeleteMarker, Upload                                             []struct{ Key, VersionId string }
	CommonPrefixes                                                                      []struct{ Prefix string }
}

func (l anyListing) names() (out []string) {
	for _, c := range l.CommonPrefixes {
		out = append(out, c.Prefix)
	}
	for _, c := range l.Contents {
		out = append(out, c.Key)
	}
	for _, c := range append(l.Version, l.DeleteMarker...) {
		out = append(out, c.Key+"="+c.VersionId)
	}
	return out
}

func listed(t *testing.T, s *Server, query string) (out anyListing) {
	t.Helper()
	w := s3req(t, s, "GET", "/demo?"+query, "")
	if err := xml.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
		t.Fatalf("%s: %d %v %s", query, w.Code, err, w.Body)
	}
	return out
}

// The aws provider asks for encoded names and decodes what it gets.
func TestListingsEncodeNamesWhenAsked(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	s3req(t, s, "PUT", "/demo/d%20r/a%2Bb%26", "x")
	initiateUpload(t, s, "demo", "u(p")
	for _, q := range []string{"list-type=2", "", "versions"} {
		if got := strings.Split(strings.Join(listed(t, s, q).names(), ""), "=")[0]; got != "d r/a+b&" {
			t.Errorf("%q: %q", q, got)
		}
		l := listed(t, s, q+"&encoding-type=url")
		if got := strings.Split(strings.Join(l.names(), ""), "=")[0]; got != "d+r/a%2Bb%26" || l.EncodingType != "url" {
			t.Errorf("%q encoded: %q %q", q, got, l.EncodingType)
		}
		if got := listed(t, s, q+"&encoding-type=url&delimiter=/").names(); len(got) != 1 || got[0] != "d+r/" {
			t.Errorf("%q, a common prefix: %q", q, got)
		}
	}
	if l := listed(t, s, "uploads&encoding-type=url"); len(l.Upload) != 1 || l.Upload[0].Key != "u%28p" {
		t.Errorf("uploads: %+v", l)
	}
	if w := s3req(t, s, "GET", "/demo?encoding-type=x", ""); w.Code != 400 {
		t.Errorf("another encoding: %d", w.Code)
	}
}

// Pages, followed the way each client follows them, miss nothing and repeat
// nothing.
func TestListingsArePaged(t *testing.T) {
	s := newTestServer(t)
	versionedBucket(t, s, "demo")
	for _, key := range []string{"a", "b/1", "b/2", "c", "d/1", "e", "f"} {
		s3req(t, s, "PUT", "/demo/"+key, "x")
	}
	s3req(t, s, "PUT", "/demo/c", "y")
	s3req(t, s, "PUT", "/demo/c", "z")
	s3req(t, s, "DELETE", "/demo/e", "")
	next := map[string]func(l anyListing) string{
		"list-type=2": func(l anyListing) string { return "&continuation-token=" + url.QueryEscape(l.NextContinuationToken) },
		"": func(l anyListing) string {
			if l.NextMarker == "" {
				l.NextMarker = l.Contents[len(l.Contents)-1].Key
			}
			return "&marker=" + url.QueryEscape(l.NextMarker)
		},
		"versions": func(l anyListing) string {
			return "&key-marker=" + url.QueryEscape(l.NextKeyMarker) + "&version-id-marker=" + l.NextVersionIdMarker
		},
	}
	for kind, follow := range next {
		for _, delimiter := range []string{"", "&delimiter=/"} {
			whole := listed(t, s, kind+delimiter).names()
			for size := 1; size <= 4; size++ {
				var got []string
				at := ""
				for pages := 0; ; pages++ {
					l := listed(t, s, fmt.Sprintf("%s%s&max-keys=%d%s", kind, delimiter, size, at))
					if n := len(l.names()); n > size || n == 0 || pages > 20 {
						t.Fatalf("%q page %d of size %d has %d", kind+delimiter, pages, size, n)
					}
					got = append(got, l.names()...)
					if !l.IsTruncated {
						break
					}
					at = follow(l)
				}
				if len(got) != len(whole) {
					t.Errorf("%q by %d: %q, want %q", kind+delimiter, size, got, whole)
				}
				seen := map[string]bool{}
				for _, name := range got {
					if seen[name] {
						t.Errorf("%q by %d: %s twice", kind+delimiter, size, name)
					}
					seen[name] = true
				}
			}
		}
	}
	if got := listed(t, s, "list-type=2&start-after=c").names(); strings.Join(got, " ") != "d/1 f" {
		t.Errorf("start-after: %q", got)
	}
	if l := listed(t, s, "list-type=2&max-keys=0"); l.IsTruncated || l.KeyCount != 0 {
		t.Errorf("none asked for: %+v", l)
	}
}

// Emptying a bucket page by page deletes the version the next page starts from.
func TestAPageStartsAfterADeletedVersion(t *testing.T) {
	s := newTestServer(t)
	versionedBucket(t, s, "demo")
	for i := 0; i < 5; i++ {
		s3req(t, s, "PUT", "/demo/k", "x")
	}
	at, deleted := "", 0
	for {
		l := listed(t, s, "versions&max-keys=2"+at)
		for _, v := range l.Version {
			s3req(t, s, "DELETE", "/demo/k?versionId="+v.VersionId, "")
			deleted++
		}
		if !l.IsTruncated {
			break
		}
		at = "&key-marker=k&version-id-marker=" + l.NextVersionIdMarker
	}
	if n := s.objects.count("demo"); n != 0 || deleted != 5 {
		t.Errorf("%d left, %d deleted", n, deleted)
	}
}
