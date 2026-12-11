package aws

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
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

// ImageConfig overrides the image's ENTRYPOINT, CMD and WORKDIR, and comes
// back as ImageConfigResponse.ImageConfig.
//
// Measured 2026-12-11 with aws-cli 1.40.33: `--image-config
// Command=app.other,WorkingDirectory=/tmp` was dropped -- the response's
// ImageConfigResponse was null, the container ran the image's
// `app.handler` in /var/task. botocore 1.38.34's model describes the three
// fields as "Configuration values that override the container image
// Dockerfile settings" and returns them in ImageConfigResponse, which the
// provider reads back, so dropping them is a plan diff as well.
func TestAnImageFunctionHonoursItsImageConfig(t *testing.T) {
	s, f := newLambdaTestServer(t)
	f.Images[imageURI] = true
	rec, doc := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", `{
		"FunctionName": "ic", "PackageType": "Image",
		"Role": "arn:aws:iam::000000000000:role/r",
		"Code": {"ImageUri": "`+imageURI+`"},
		"ImageConfig": {"EntryPoint": ["/lambda-entrypoint.sh", "--flag"],
			"Command": ["app.other"], "WorkingDirectory": "/tmp"}}`)
	if rec.Code != 201 {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	icr, _ := doc["ImageConfigResponse"].(map[string]any)
	ic, _ := icr["ImageConfig"].(map[string]any)
	if ic == nil || ic["WorkingDirectory"] != "/tmp" || len(ic["Command"].([]any)) != 1 {
		t.Errorf("ImageConfigResponse = %v, want the ImageConfig back", doc["ImageConfigResponse"])
	}
	waitSettled(t, s, "ic")
	opts := runOptionsOf(t, f, "ic")
	name := opts.Name
	if opts.Entrypoint != "/lambda-entrypoint.sh" {
		t.Errorf("entrypoint = %q, want /lambda-entrypoint.sh", opts.Entrypoint)
	}
	if want := []string{"--flag", "app.other"}; !reflect.DeepEqual(opts.Args, want) {
		t.Errorf("args = %q, want %q", opts.Args, want)
	}
	if opts.WorkDir != "/tmp" {
		t.Errorf("working directory = %q, want /tmp", opts.WorkDir)
	}

	// An update replaces it and restarts the container with the new one.
	rec, doc = lambdaCall(t, s, http.MethodPut, "/2015-03-31/functions/ic/configuration",
		`{"ImageConfig": {"Command": ["app.third"]}}`)
	if rec.Code != 200 {
		t.Fatalf("update = %d %s", rec.Code, rec.Body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		// By NAME from the run history: the restart removes the container
		// before starting its replacement, so a lookup through the live
		// containers can find none (CI's -race leg did, 2026-12-11).
		opts, _ = f.LastRunOptionsFor(name)
		if reflect.DeepEqual(opts.Args, []string{"app.third"}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the update the container runs %q, want [app.third]", opts.Args)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if opts.Entrypoint != "" || opts.WorkDir != "" {
		t.Errorf("the replaced ImageConfig kept entrypoint %q / workdir %q", opts.Entrypoint, opts.WorkDir)
	}
}

func runOptionsOf(t *testing.T, f *docker.Fake, fn string) docker.RunOptions {
	t.Helper()
	for _, c := range f.Containers() {
		if strings.Contains(c.Name, "-"+fn+"-") {
			if opts, ok := f.LastRunOptionsFor(c.Name); ok {
				return opts
			}
		}
	}
	t.Fatalf("no container for %s: %v", fn, f.Containers())
	return docker.RunOptions{}
}

// GetFunction reports an Image function's code as the image it runs.
//
// Measured 2026-12-11 with aws provider 5.x: an aws_lambda_function with
// package_type Image applied, and the next `terraform plan` exited 2
// wanting `+ image_uri = "nimbus-imgfn:1"`, because `aws lambda
// get-function` answered Code as {"RepositoryType":"S3","Location":""}
// with no ImageUri. botocore 1.38.34's FunctionCodeLocation carries
// ImageUri ("URI of a container image") and ResolvedImageUri ("The
// resolved URI for the image") beside RepositoryType.
func TestGetFunctionReportsAnImageFunctionsImage(t *testing.T) {
	s, f := newLambdaTestServer(t)
	f.Images[imageURI] = true
	if rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", `{
		"FunctionName": "img", "PackageType": "Image",
		"Role": "arn:aws:iam::000000000000:role/r",
		"Code": {"ImageUri": "`+imageURI+`"}}`); rec.Code != 201 {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	_, doc := lambdaCall(t, s, http.MethodGet, "/2015-03-31/functions/img", "")
	code, _ := doc["Code"].(map[string]any)
	if code["RepositoryType"] != "ECR" || code["ImageUri"] != imageURI || code["ResolvedImageUri"] != imageURI {
		t.Errorf("Code = %v, want RepositoryType ECR with ImageUri and ResolvedImageUri %q", code, imageURI)
	}
	if _, ok := code["Location"]; ok {
		t.Errorf("an Image function's Code carries a Location: %v", code)
	}
}
