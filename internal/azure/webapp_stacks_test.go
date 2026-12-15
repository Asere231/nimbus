package azure

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// functionAppStacks answers the listing `az functionapp create` reads
// before it sends anything.
//
// Measured with az 2.90.0 on 2026-12-15:
//
//	az functionapp create -n X -g rg --storage-account S --plan P \
//	  --runtime python --runtime-version 3.11 --functions-version 4
//	ERROR: Runtime python not supported for os linux. Supported runtimes
//	for os linux are: []. Run 'az functionapp list-runtimes' for more
//	details on supported runtimes.
//
// Nothing reached the server: az refused client-side, because
// GET /providers/Microsoft.Web/functionAppStacks answered {"value":[]}
// from the ordinary empty-collection path while webAppStacks was
// populated. The same shape as `az containerapp env create` refusing
// every region against a provider listing with no locations -- an empty
// listing is a refusal before a request exists.
//
// az hits the GLOBAL path (read off --debug):
// https://localhost:4701/providers/Microsoft.Web/functionAppStacks?api-version=2025-05-01
// not the location-scoped one its flex path uses.
func TestFunctionAppStacksListsWhatAzReads(t *testing.T) {
	s, _ := newWebRunServer(t)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"https://localhost:4701/providers/Microsoft.Web/functionAppStacks?api-version=2025-05-01", nil))
	if rec.Code != 200 {
		t.Fatalf("functionAppStacks = %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Value []struct {
			Name       string `json:"name"`
			Properties struct {
				MajorVersions []struct {
					MinorVersions []struct {
						Value         string `json:"value"`
						StackSettings struct {
							LinuxRuntimeSettings *struct {
								RuntimeVersion  string            `json:"runtimeVersion"`
								IsHidden        bool              `json:"isHidden"`
								IsDeprecated    bool              `json:"isDeprecated"`
								SupportedVers   []string          `json:"supportedFunctionsExtensionVersions"`
								AppSettingsDict map[string]string `json:"appSettingsDictionary"`
								SiteConfigDict  map[string]any    `json:"siteConfigPropertiesDictionary"`
								AppInsights     *struct {
									IsSupported bool `json:"isSupported"`
								} `json:"appInsightsSettings"`
								GitHubActions *struct {
									IsSupported bool `json:"isSupported"`
								} `json:"gitHubActionSettings"`
							} `json:"linuxRuntimeSettings"`
						} `json:"stackSettings"`
					} `json:"minorVersions"`
				} `json:"majorVersions"`
			} `json:"properties"`
		} `json:"value"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decoding the listing: %v", err)
	}
	if len(got.Value) == 0 {
		t.Fatal("the listing is empty, which is what az refuses every runtime on")
	}

	// _parse_minor_version (appservice/custom.py) takes the runtime NAME
	// from appSettingsDictionary.FUNCTIONS_WORKER_RUNTIME, falling back to
	// the stack's own name, and the VERSION from the minorVersion's
	// `value` with every non-digit and non-"." character stripped. It
	// skips a setting marked hidden or deprecated, requires a non-empty
	// supportedFunctionsExtensionVersions, and dereferences
	// appInsightsSettings.is_supported and gitHubActionSettings with no
	// null check -- so both objects have to be present.
	seen := map[string]bool{}
	for _, st := range got.Value {
		for _, maj := range st.Properties.MajorVersions {
			for _, min := range maj.MinorVersions {
				ls := min.StackSettings.LinuxRuntimeSettings
				if ls == nil {
					t.Errorf("stack %q has a minor version with no linuxRuntimeSettings", st.Name)
					continue
				}
				if ls.IsHidden || ls.IsDeprecated {
					t.Errorf("stack %q advertises a hidden or deprecated version, which az skips", st.Name)
				}
				if ls.AppInsights == nil {
					t.Errorf("stack %q has no appInsightsSettings; az dereferences is_supported", st.Name)
				}
				if ls.GitHubActions == nil {
					t.Errorf("stack %q has no gitHubActionSettings; az reads it with no null check", st.Name)
				}
				if len(ls.SupportedVers) == 0 {
					t.Errorf("stack %q version %q supports no functions version, so az drops it",
						st.Name, min.Value)
				}
				if ls.SiteConfigDict["linuxFxVersion"] == nil {
					t.Errorf("stack %q version %q has no siteConfigPropertiesDictionary.linuxFxVersion",
						st.Name, min.Value)
				}
				name := ls.AppSettingsDict["FUNCTIONS_WORKER_RUNTIME"]
				if name == "" {
					name = st.Name
				}
				seen[name+" "+min.Value] = true
			}
		}
	}
	// The one runtime the measured command asks for.
	if !seen["python 3.11"] {
		t.Errorf("the listing does not offer python 3.11, which az refused: %v", seen)
	}
	// `--functions-version 4` is matched against the supported versions
	// with the same stripping, so "~4" must be among them.
	found4 := false
	for _, st := range got.Value {
		for _, maj := range st.Properties.MajorVersions {
			for _, min := range maj.MinorVersions {
				for _, v := range min.StackSettings.LinuxRuntimeSettings.SupportedVers {
					if strings.Contains(v, "4") {
						found4 = true
					}
				}
			}
		}
	}
	if !found4 {
		t.Error("no stack supports functions extension version 4")
	}
}

// Every runtime the listing advertises is one Nimbus can really host.
//
// A listing is a promise: a stack az accepts because Nimbus offered it,
// and that functionImageFor then refuses, is a create that fails after
// the site exists -- the vault advertising six capabilities and refusing
// four, one service over. So the listing is DERIVED from functionImages
// rather than written beside it, and this asserts the two cannot drift:
// an entry added to one and not the other fails here by name.
func TestEveryAdvertisedFunctionRuntimeCanBeHosted(t *testing.T) {
	s, _ := newWebRunServer(t)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"https://localhost:4701/providers/Microsoft.Web/functionAppStacks?api-version=2025-05-01", nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	advertised := 0
	for _, raw := range toList(got["value"]) {
		st, _ := raw.(map[string]any)
		props, _ := st["properties"].(map[string]any)
		for _, rawMaj := range toList(props["majorVersions"]) {
			maj, _ := rawMaj.(map[string]any)
			for _, rawMin := range toList(maj["minorVersions"]) {
				min, _ := rawMin.(map[string]any)
				settings, _ := min["stackSettings"].(map[string]any)
				ls, _ := settings["linuxRuntimeSettings"].(map[string]any)
				cfg, _ := ls["siteConfigPropertiesDictionary"].(map[string]any)
				fx := str(cfg["linuxFxVersion"])
				if fx == "" {
					t.Errorf("an advertised version carries no linuxFxVersion")
					continue
				}
				advertised++
				body := map[string]any{
					"kind":       "functionapp,linux",
					"properties": map[string]any{"siteConfig": map[string]any{"linuxFxVersion": fx}},
				}
				if _, err := functionImageFor(body); err != nil {
					t.Errorf("the listing advertises %q, which Nimbus cannot host: %v", fx, err)
				}
			}
		}
	}
	if advertised == 0 {
		t.Fatal("nothing advertised, so this asserted nothing")
	}
	if advertised != len(functionImages) {
		t.Errorf("the listing advertises %d versions and Nimbus hosts %d; the two have drifted",
			advertised, len(functionImages))
	}
}
