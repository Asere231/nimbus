package aws

import (
	"net/http"
	"strings"
	"testing"
)

const imageURI = "nimbus-test/handler:1"

// A PackageType: Image function carries no zip: the image IS the code.
//
// Measured 2026-12-11 with aws-cli 1.40.33: `aws lambda create-function
// --package-type Image --code ImageUri=... --role ...` was refused with
// `InvalidParameterValueException: Code must contain either ZipFile or
// S3Bucket and S3Key`. The image's own code must also not be hidden: a
// container image function has its handler baked in, so mounting an empty
// /var/task over it would leave the runtime nothing to load, and passing
// a handler would override the image's own CMD.
func TestAnImageFunctionNeedsNoZipAndRunsTheImageAsBuilt(t *testing.T) {
	s, f := newLambdaTestServer(t)
	f.Images[imageURI] = true
	rec, doc := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", `{
		"FunctionName": "img", "PackageType": "Image",
		"Role": "arn:aws:iam::000000000000:role/r",
		"Code": {"ImageUri": "`+imageURI+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if doc["PackageType"] != "Image" {
		t.Errorf("PackageType = %v, want Image", doc["PackageType"])
	}
	if sha, _ := doc["CodeSha256"].(string); sha == "" {
		t.Errorf("CodeSha256 is empty; the provider compares it between reads")
	}
	waitSettled(t, s, "img")

	var found bool
	for _, c := range f.Containers() {
		if !strings.Contains(c.Name, "img") {
			continue
		}
		opts, ok := f.LastRunOptionsFor(c.Name)
		if !ok {
			continue
		}
		found = true
		if opts.Image != imageURI {
			t.Errorf("ran image %q, want %q", opts.Image, imageURI)
		}
		for _, dest := range opts.VolumesRO {
			if dest == "/var/task" {
				t.Errorf("an image function had /var/task mounted over its own code")
			}
		}
		if len(opts.Args) != 0 {
			t.Errorf("an image function was given a command %v, overriding the image's CMD", opts.Args)
		}
	}
	if !found {
		t.Fatalf("no container was started for the image function: %v", f.Containers())
	}
}

// An Image function still needs its image.
func TestAnImageFunctionWithoutAnImageURIIsRefused(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", `{
		"FunctionName": "img", "PackageType": "Image",
		"Role": "arn:aws:iam::000000000000:role/r", "Code": {}}`)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "ImageUri") {
		t.Errorf("create = %d %s, want 400 naming ImageUri", rec.Code, rec.Body)
	}
}
