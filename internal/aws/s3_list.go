package aws

import (
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The listings of a bucket: its objects, by ListObjects or ListObjectsV2, and
// their versions.
//
// Two things here are easy to leave out and lose data quietly. A page holds at
// most 1,000 names, so a longer listing must say where the next page starts;
// without that a client copies the first thousand and reports success. And
// encoding-type=url asks for names percent-encoded, which the aws provider
// then decodes whether they were or not: measured 2026-12-23 with 5.100.0, a
// key "a+b" listed as it is came back as "a b", its deletion succeeded, and
// force_destroy went round for ever, over a hundred thousand times.

type listObjectsResult struct {
	XMLName        xml.Name       `xml:"ListBucketResult"`
	Xmlns          string         `xml:"xmlns,attr"`
	Name           string         `xml:"Name"`
	Prefix         string         `xml:"Prefix"`
	Marker         *string        `xml:"Marker"`
	NextMarker     string         `xml:"NextMarker,omitempty"`
	StartAfter     string         `xml:"StartAfter,omitempty"`
	Token          string         `xml:"ContinuationToken,omitempty"`
	NextToken      string         `xml:"NextContinuationToken,omitempty"`
	Delimiter      string         `xml:"Delimiter,omitempty"`
	EncodingType   string         `xml:"EncodingType,omitempty"`
	KeyCount       *int           `xml:"KeyCount"`
	MaxKeys        int            `xml:"MaxKeys"`
	IsTruncated    bool           `xml:"IsTruncated"`
	Contents       []listedObject `xml:"Contents"`
	CommonPrefixes []commonPrefix `xml:"CommonPrefixes"`
}

type listedObject struct {
	Key          string      `xml:"Key"`
	LastModified string      `xml:"LastModified"`
	ETag         string      `xml:"ETag"`
	Size         int64       `xml:"Size"`
	StorageClass string      `xml:"StorageClass"`
	Owner        *aclGrantee `xml:"Owner"`
}

type commonPrefix struct {
	Prefix string `xml:"Prefix"`
}

// listing is what the three requests have in common.
type listing struct {
	prefix, delimiter, encoding string
	max                         int

	reported int
	last     string // the last name reported: a key, or a common prefix
}

func newListing(q url.Values) (*listing, *apiError) {
	l := &listing{prefix: q.Get("prefix"), delimiter: q.Get("delimiter"), encoding: q.Get("encoding-type"), max: 1000}
	if l.encoding != "" && l.encoding != "url" {
		return nil, errorf(400, "InvalidArgument", "Invalid Encoding Method specified in Request")
	}
	if v := q.Get("max-keys"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, errorf(400, "InvalidArgument", "Provided max-keys not an integer or within integer range")
		}
		l.max = min(n, l.max)
	}
	return l, nil
}

// encode is a name as this listing sends it.
func (l *listing) encode(name string) string {
	if l.encoding == "" {
		return name
	}
	return strings.ReplaceAll(url.QueryEscape(name), "%2F", "/")
}

// rolled is the name a key is reported under. A delimiter rolls everything
// below it into a common prefix, which is how a client shows folders for a
// store that has none.
func (l *listing) rolled(key string) (name string, common bool) {
	if l.delimiter != "" {
		if i := strings.Index(key[len(l.prefix):], l.delimiter); i >= 0 {
			return key[:len(l.prefix)+i+len(l.delimiter)], true
		}
	}
	return key, false
}

// full says that the page has no room for another name.
func (l *listing) full() bool { return l.reported >= l.max }

func (l *listing) report(name string) { l.reported, l.last = l.reported+1, name }

func (s *Server) listObjects(w http.ResponseWriter, r *http.Request, bucketName string) *apiError {
	if _, aerr := s.loadBucket(bucketName); aerr != nil {
		return aerr
	}
	q := r.URL.Query()
	l, aerr := newListing(q)
	if aerr != nil {
		return aerr
	}
	v2 := q.Get("list-type") == "2"
	doc := listObjectsResult{Xmlns: s3Namespace, Name: bucketName, Prefix: l.encode(l.prefix), Delimiter: l.encode(l.delimiter),
		EncodingType: l.encoding, MaxKeys: l.max}
	after := q.Get("marker")
	if v2 {
		after = q.Get("start-after")
		doc.StartAfter = l.encode(after)
		if token := q.Get("continuation-token"); token != "" {
			name, err := base64.URLEncoding.DecodeString(token)
			if err != nil {
				return errorf(400, "InvalidArgument", "The continuation token provided is incorrect")
			}
			doc.Token, after = token, string(name)
		}
	} else {
		marker := l.encode(after)
		doc.Marker = &marker
	}

	for _, info := range s.objects.list(bucketName, l.prefix) {
		name, common := l.rolled(info.Key)
		// The marker may be a key inside a folder whose later keys are still to
		// come, or the folder itself, which is then done with.
		if info.Key <= after || name == after || common && name == l.last {
			continue
		}
		if l.full() {
			doc.IsTruncated = l.max > 0
			break
		}
		l.report(name)
		if common {
			doc.CommonPrefixes = append(doc.CommonPrefixes, commonPrefix{Prefix: l.encode(name)})
			continue
		}
		object := listedObject{Key: l.encode(info.Key), LastModified: info.LastModified.Format(time.RFC3339),
			ETag: info.ETag, Size: info.Size, StorageClass: storageClass(info)}
		if !v2 || q.Get("fetch-owner") == "true" {
			object.Owner = &aclGrantee{ID: s.s3OwnerID(), Name: "nimbus"}
		}
		doc.Contents = append(doc.Contents, object)
	}
	switch {
	case v2:
		doc.KeyCount = &l.reported
		if doc.IsTruncated {
			doc.NextToken = base64.URLEncoding.EncodeToString([]byte(l.last))
		}
	case doc.IsTruncated && l.delimiter != "":
		// "This element is returned only if you have the delimiter request
		// parameter specified": without one a client goes on from the last key.
		doc.NextMarker = l.encode(l.last)
	}
	writeXML(w, 200, doc)
	return nil
}

type listVersionsResult struct {
	XMLName             xml.Name `xml:"ListVersionsResult"`
	Xmlns               string   `xml:"xmlns,attr"`
	Name                string   `xml:"Name"`
	Prefix              string   `xml:"Prefix"`
	KeyMarker           string   `xml:"KeyMarker"`
	VersionIDMarker     string   `xml:"VersionIdMarker"`
	NextKeyMarker       string   `xml:"NextKeyMarker,omitempty"`
	NextVersionIDMarker string   `xml:"NextVersionIdMarker,omitempty"`
	Delimiter           string   `xml:"Delimiter,omitempty"`
	EncodingType        string   `xml:"EncodingType,omitempty"`
	MaxKeys             int      `xml:"MaxKeys"`
	IsTruncated         bool     `xml:"IsTruncated"`
	Versions            []objectVersion
	DeleteMarkers       []deleteMarkerEntry
	CommonPrefixes      []commonPrefix `xml:"CommonPrefixes"`
}

type objectVersion struct {
	XMLName      xml.Name `xml:"Version"`
	Key          string   `xml:"Key"`
	VersionID    string   `xml:"VersionId"`
	IsLatest     bool     `xml:"IsLatest"`
	LastModified string   `xml:"LastModified"`
	ETag         string   `xml:"ETag"`
	Size         int64    `xml:"Size"`
	StorageClass string   `xml:"StorageClass"`
}

// deleteMarkerEntry is a DIFFERENT element from a version, not a version with
// a flag: a marker has no bytes, so no ETag, size or storage class. It has its
// own type because a type whose XMLName is "Version" cannot be written as
// "DeleteMarker": the XMLName wins over the field's tag.
type deleteMarkerEntry struct {
	XMLName      xml.Name `xml:"DeleteMarker"`
	Key          string   `xml:"Key"`
	VersionID    string   `xml:"VersionId"`
	IsLatest     bool     `xml:"IsLatest"`
	LastModified string   `xml:"LastModified"`
}

// listObjectVersions answers GET /{bucket}?versions, every version of every
// key, newest first within a key.
//
// This is how the aws provider empties a versioned bucket for force_destroy.
// Until it existed the call got the empty document of a sub-resource nobody
// serves: the provider deleted nothing, and the destroy retried for ever.
//
// A bucket that never had versioning reports each object once, as version
// "null". That is the id real S3 gives it, and it has to be a real one, since
// emptying a bucket is a list followed by a delete per version.
func (s *Server) listObjectVersions(w http.ResponseWriter, r *http.Request, bucketName string) *apiError {
	q := r.URL.Query()
	l, aerr := newListing(q)
	if aerr != nil {
		return aerr
	}
	after, afterVersion := q.Get("key-marker"), q.Get("version-id-marker")
	if after == "" && afterVersion != "" {
		return errorf(400, "InvalidArgument", "A version-id marker cannot be specified without a key marker.")
	}
	doc := listVersionsResult{Xmlns: s3Namespace, Name: bucketName, Prefix: l.encode(l.prefix), Delimiter: l.encode(l.delimiter),
		KeyMarker: l.encode(after), VersionIDMarker: afterVersion, EncodingType: l.encoding, MaxKeys: l.max}
	versions := s.objects.versions(bucketName, l.prefix)
	// A client that empties a bucket has deleted the version it goes on from.
	passed := !slices.ContainsFunc(versions, func(v objectInfo) bool { return v.Key == after && v.VersionID == afterVersion })
	seen, version := "", ""
	for i, info := range versions {
		isLatest := i == 0 || info.Key != seen
		seen = info.Key
		name, common := l.rolled(info.Key)
		switch {
		case info.Key < after || common && (name == after || name == l.last):
			continue
		case info.Key == after && afterVersion == "":
			continue
		case info.Key == after && !passed:
			passed = info.VersionID == afterVersion
			continue
		}
		if l.full() {
			doc.IsTruncated = l.max > 0
			break
		}
		l.report(name)
		version = info.VersionID
		modified := info.LastModified.Format(time.RFC3339)
		switch {
		case common:
			version = ""
			doc.CommonPrefixes = append(doc.CommonPrefixes, commonPrefix{Prefix: l.encode(name)})
		case info.DeleteMarker:
			doc.DeleteMarkers = append(doc.DeleteMarkers, deleteMarkerEntry{Key: l.encode(name), VersionID: version, IsLatest: isLatest, LastModified: modified})
		default:
			doc.Versions = append(doc.Versions, objectVersion{Key: l.encode(name), VersionID: version, IsLatest: isLatest,
				LastModified: modified, ETag: info.ETag, Size: info.Size, StorageClass: storageClass(info)})
		}
	}
	if doc.IsTruncated {
		doc.NextKeyMarker, doc.NextVersionIDMarker = l.encode(l.last), version
	}
	writeXML(w, 200, doc)
	return nil
}
