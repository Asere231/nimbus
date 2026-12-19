package storage

import (
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Get and Set Container ACL.
//
// One call carries two unrelated-looking things, and that is the shape to
// keep in mind: the stored access policies (the XML body) and the public
// access level (the x-ms-blob-public-access header). Azure REPLACES both on
// every Set -- there is no "just the policies" form -- so a call with no
// header makes the container private. azurerm depends on exactly that: it
// turns public access off by sending this call with no header and no body
// (giovanni's SetAccessControl, "If this header is not included in the
// request, container data is private to the account owner").
//
// Nimbus used to answer this call 200 and keep neither half. See
// acl_test.go for what that broke.

type signedIdentifiersXML struct {
	XMLName     xml.Name              `xml:"SignedIdentifiers"`
	Identifiers []signedIdentifierXML `xml:"SignedIdentifier"`
}

type signedIdentifierXML struct {
	ID     string          `xml:"Id"`
	Policy accessPolicyXML `xml:"AccessPolicy"`
}

// accessPolicyXML omits an empty field rather than writing an empty
// element: a policy that leaves the expiry to its tokens HAS no expiry, and
// an element with nothing in it would be parsed by a client as one that was
// set to the empty string.
type accessPolicyXML struct {
	Start      string `xml:"Start,omitempty"`
	Expiry     string `xml:"Expiry,omitempty"`
	Permission string `xml:"Permission,omitempty"`
}

func policiesXML(pols []AccessPolicy) signedIdentifiersXML {
	doc := signedIdentifiersXML{}
	for _, p := range pols {
		doc.Identifiers = append(doc.Identifiers, signedIdentifierXML{
			ID:     p.ID,
			Policy: accessPolicyXML{Start: p.Start, Expiry: p.Expiry, Permission: p.Permission},
		})
	}
	return doc
}

func getContainerACL(w http.ResponseWriter, c *Container) string {
	doc := policiesXML(c.AccessPolicies())
	if c.PublicAccess != "" {
		w.Header().Set("x-ms-blob-public-access", c.PublicAccess)
	}
	w.Header().Set("ETag", c.ETag)
	w.Header().Set("Last-Modified", httpTime(c.Modified))
	writeXML(w, 200, doc)
	return ""
}

// setContainerACL validates the WHOLE request before changing anything, so
// a refused call leaves both halves as they were. It returns an activity
// note, empty when the call succeeded.
func (h *Handler) setContainerACL(w http.ResponseWriter, r *http.Request, a *Account, c *Container) string {
	level := r.Header.Get("x-ms-blob-public-access")
	switch level {
	case "", "blob", "container":
	default:
		WriteError(w, 400, "InvalidHeaderValue",
			"x-ms-blob-public-access must be blob or container (or absent, for private); got "+
				strconv.Quote(level)+".")
		return "blob: set container acl refused: public access " + strconv.Quote(level)
	}
	if level != "" {
		if ref := h.publicAccessRefused(a); ref != nil {
			WriteError(w, ref.status(), ref.Code, ref.Msg)
			return "blob: public container refused"
		}
	}

	pols, why := readPolicies(w, r, "container")
	if why != "" {
		return "blob: set container acl refused: " + why
	}
	c.SetAccess(level, pols)
	c.ETag, c.Modified = newETag(), time.Now().UTC()
	w.Header().Set("ETag", c.ETag)
	w.Header().Set("Last-Modified", httpTime(c.Modified))
	setCommonHeaders(w)
	w.WriteHeader(200)
	return ""
}

// readPolicies reads the stored access policies of a container or a share from
// a Set ACL body. why is "" when they are good; otherwise it is answered.
func readPolicies(w http.ResponseWriter, r *http.Request, what string) (policies []AccessPolicy, why string) {
	// 64 KiB is far more than five policies can take; a body larger than
	// that is not an ACL.
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		WriteError(w, 400, "InvalidXmlDocument", "The ACL body could not be read: "+err.Error())
		return nil, "unreadable body"
	}
	var doc signedIdentifiersXML
	// An EMPTY body is legal and means "no stored policies" -- it is what
	// azurerm sends. It must not be refused as malformed XML.
	if strings.TrimSpace(string(raw)) != "" {
		if err := xml.Unmarshal(raw, &doc); err != nil {
			WriteError(w, 400, "InvalidXmlDocument",
				"The ACL body is not a valid SignedIdentifiers XML document: "+err.Error())
			return nil, "bad XML"
		}
	}

	if n := len(doc.Identifiers); n > MaxAccessPolicies {
		WriteError(w, 400, "InvalidXmlDocument",
			"A "+what+" may hold at most "+strconv.Itoa(MaxAccessPolicies)+
				" stored access policies; this request sets "+strconv.Itoa(n)+".")
		return nil, "too many policies"
	}
	pols := make([]AccessPolicy, 0, len(doc.Identifiers))
	for _, si := range doc.Identifiers {
		id := strings.TrimSpace(si.ID)
		if id == "" || len(id) > MaxAccessPolicyID {
			WriteError(w, 400, "InvalidXmlNodeValue",
				"A stored access policy Id must be 1 to "+strconv.Itoa(MaxAccessPolicyID)+
					" characters; got "+strconv.Itoa(len(id))+".")
			return nil, "bad policy id"
		}
		p := AccessPolicy{
			ID:         id,
			Start:      strings.TrimSpace(si.Policy.Start),
			Expiry:     strings.TrimSpace(si.Policy.Expiry),
			Permission: strings.TrimSpace(si.Policy.Permission),
		}
		// A time that cannot be read is refused NOW rather than stored and
		// refused at every use: the person who wrote it is the one making
		// this call, and the token holder later is not.
		for name, v := range map[string]string{"Start": p.Start, "Expiry": p.Expiry} {
			if v == "" {
				continue
			}
			if _, err := parseSASTime(v); err != nil {
				WriteError(w, 400, "InvalidXmlNodeValue",
					"Stored access policy "+strconv.Quote(id)+" has a "+name+
						" Nimbus cannot read as a time: "+strconv.Quote(v)+".")
				return nil, "bad " + name
			}
		}
		pols = append(pols, p)
	}
	return pols, ""
}
