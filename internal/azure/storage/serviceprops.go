package storage

import (
	"encoding/xml"
	"net/http"
	"strconv"
	"strings"
)

// propsDoc is a service's settings document, element by element. Set Service
// Properties changes the elements it sends: "If you omit a root element, the
// existing settings for the service for that functionality are preserved."
// Until 2026-12-19 the document sent replaced the whole one, so turning on
// metrics forgot the logging settings.
type propsDoc struct {
	XMLName xml.Name   `xml:"StorageServiceProperties"`
	Items   []propsElt `xml:",any"`
}

type propsElt struct {
	XMLName xml.Name
	Inner   string `xml:",innerxml"`
}

func parseProps(raw []byte) (d propsDoc, err error) {
	err = xml.Unmarshal(raw, &d)
	return d, err
}

func (d propsDoc) xml() []byte {
	out, _ := xml.Marshal(d)
	return append([]byte(xml.Header), out...)
}

func (d *propsDoc) merge(with propsDoc) {
	for _, e := range with.Items {
		d.set(e)
	}
}

func (d *propsDoc) set(e propsElt) {
	for i := range d.Items {
		if d.Items[i].XMLName.Local == e.XMLName.Local {
			d.Items[i] = e
			return
		}
	}
	d.Items = append(d.Items, e)
}

const retentionElt = "DeleteRetentionPolicy"

// servicePropsDoc is the document a GET answers. Blob soft delete is the
// account's, held by ARM and changed from either side, so it is written in
// each time and what the stored document says of it is not read.
func (h *Handler) servicePropsDoc(a *Account, svc Service) propsDoc {
	doc, err := parseProps(a.ServiceProps[svc])
	if err != nil {
		raw, _ := xml.Marshal(defaultServiceProperties(svc))
		doc, _ = parseProps(raw)
	}
	if svc != ServiceBlob {
		return doc
	}
	set := h.settings(a)
	inner := "<Enabled>false</Enabled>"
	if set.BlobRetention > 0 {
		inner = "<Enabled>true</Enabled><Days>" + strconv.Itoa(set.BlobRetention) + "</Days>" +
			"<AllowPermanentDelete>" + strconv.FormatBool(set.PermanentDelete) + "</AllowPermanentDelete>"
	}
	doc.set(propsElt{XMLName: xml.Name{Local: retentionElt}, Inner: inner})
	return doc
}

// takeRetention hands a sent DeleteRetentionPolicy to ARM. It answers the
// refusal itself.
func (h *Handler) takeRetention(w http.ResponseWriter, a *Account, sent propsDoc) bool {
	for _, e := range sent.Items {
		if e.XMLName.Local != retentionElt {
			continue
		}
		var p struct{ Enabled, Days, AllowPermanentDelete string }
		_ = xml.Unmarshal([]byte("<p>"+e.Inner+"</p>"), &p)
		on := func(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "true") }
		days := 0
		if on(p.Enabled) {
			days, _ = strconv.Atoi(strings.TrimSpace(p.Days))
			if days < 1 || days > 365 {
				WriteError(w, 400, "InvalidXmlNodeValue",
					"DeleteRetentionPolicy Days must be a number from 1 to 365; got "+strconv.Quote(p.Days)+".")
				return false
			}
		}
		if h.SetBlobRetention == nil {
			continue
		}
		if why := h.SetBlobRetention(a.Name, days, days > 0 && on(p.AllowPermanentDelete)); why != "" {
			WriteError(w, 400, "UnsupportedXmlNode", why)
			return false
		}
	}
	return true
}
