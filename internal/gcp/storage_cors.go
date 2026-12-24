package gcp

import (
	"net/http"
	"strings"
)

// CORS, which the two APIs answer differently
// (docs.cloud.google.com/storage/docs/cross-origin, read 2026-12-24). The JSON
// API allows every origin whatever the bucket says; the XML API, which is what
// a public object's address and a signed URL are, follows the bucket's
// configuration. A page that works against one and fails against the other is
// usually this.

const jsonMethods = "DELETE, GET, HEAD, PATCH, POST, PUT"

// jsonCORS adds the JSON API's headers, and reports whether the request was a
// preflight and is answered.
func jsonCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Add("Vary", "Origin")
	if r.Method != http.MethodOptions {
		return false
	}
	w.Header().Set("Access-Control-Allow-Methods", jsonMethods)
	if asked := r.Header.Get("Access-Control-Request-Headers"); asked != "" {
		w.Header().Set("Access-Control-Allow-Headers", asked)
	}
	w.Header().Set("Access-Control-Max-Age", "3600")
	w.WriteHeader(http.StatusOK)
	return true
}

// xmlCORS is the same for the XML API: with no rule that matches, the answer
// is the same but for the headers, and the browser keeps it from the page.
func xmlCORS(w http.ResponseWriter, r *http.Request, bucket map[string]any) bool {
	origin, method := r.Header.Get("Origin"), r.Method
	preflight := method == http.MethodOptions
	if preflight {
		method = r.Header.Get("Access-Control-Request-Method")
	}
	rules, _ := bucket["cors"].([]any)
	for _, raw := range rules {
		rule := mapOf(raw)
		if origin == "" || !corsHas(rule["origin"], origin) || !corsHas(rule["method"], method) {
			continue
		}
		headers := stringList(rule["responseHeader"])
		if preflight && !headersAllowed(rule["responseHeader"], r.Header.Get("Access-Control-Request-Headers")) {
			continue
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
		if !preflight {
			w.Header().Set("Access-Control-Expose-Headers", strings.Join(headers, ", "))
			return false
		}
		w.Header().Set("Access-Control-Allow-Methods", strings.Join(stringList(rule["method"]), ", "))
		w.Header().Set("Access-Control-Allow-Headers", strings.Join(headers, ", "))
		w.Header().Set("Access-Control-Max-Age", orDefaultString(asDecimal(rule["maxAgeSeconds"]), "3600"))
		break
	}
	if preflight {
		w.WriteHeader(http.StatusOK)
	}
	return preflight
}

func corsHas(list any, value string) bool {
	for _, one := range stringList(list) {
		if one == "*" || strings.EqualFold(one, value) {
			return true
		}
	}
	return false
}

func headersAllowed(allowed any, asked string) bool {
	for _, h := range strings.Split(asked, ",") {
		if h = strings.TrimSpace(h); h != "" && !corsHas(allowed, h) {
			return false
		}
	}
	return true
}
