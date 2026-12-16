package azure

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// `az webapp create` against Nimbus, both paths, read the way az reads
// them. Measured 2026-12-11 with az 2.90.0:
//
//   - `--runtime PYTHON:3.11` was refused before any create, "Linux
//     Runtime 'PYTHON|3.11' is not supported", because
//     GET /providers/Microsoft.Web/webAppStacks answered {"value":[]};
//   - `--container-image-name nginx:alpine` created the site and then
//     crashed parsing POST .../publishxml, which answered JSON {}, as XML:
//     "ExpatError: not well-formed (invalid token): line 1, column 0" --
//     and `az webapp show` crashes the same way, because it fills the FTP
//     URL from the same call;
//   - `az webapp list` answered [] with the site there, because az sends
//     no `kind`, Nimbus stored none, and az's list_webapp drops a null one.

// az 2.90.0's _StackRuntimeHelper (appservice/custom.py) walks
// value[].properties.majorVersions[].minorVersions[].stackSettings
// .linuxRuntimeSettings, skips a setting that is hidden or deprecated,
// matches runtimeVersion against `--runtime` without regard to case, and
// reads gitHubActionSettings.isSupported with no null check.
func TestWebAppStacksListTheLinuxRuntimesAzMatches(t *testing.T) {
	s := newTestServerForFunctions(t)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/providers/Microsoft.Web/webAppStacks?api-version=2025-05-01", nil))
	if rec.Code != 200 {
		t.Fatalf("GET webAppStacks = %d %s", rec.Code, rec.Body)
	}
	var doc struct {
		Value []struct {
			Name       string `json:"name"`
			Properties struct {
				DisplayText   string `json:"displayText"`
				MajorVersions []struct {
					MinorVersions []struct {
						StackSettings struct {
							Linux *struct {
								RuntimeVersion string `json:"runtimeVersion"`
								IsHidden       bool   `json:"isHidden"`
								IsDeprecated   bool   `json:"isDeprecated"`
								GitHub         *struct {
									IsSupported *bool `json:"isSupported"`
								} `json:"gitHubActionSettings"`
							} `json:"linuxRuntimeSettings"`
						} `json:"stackSettings"`
					} `json:"minorVersions"`
				} `json:"majorVersions"`
			} `json:"properties"`
		} `json:"value"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	found := map[string]bool{}
	for _, stack := range doc.Value {
		if stack.Properties.DisplayText == "" {
			t.Errorf("stack %q has no displayText, which az reads", stack.Name)
		}
		for _, major := range stack.Properties.MajorVersions {
			for _, minor := range major.MinorVersions {
				l := minor.StackSettings.Linux
				if l == nil || l.IsHidden || l.IsDeprecated {
					continue
				}
				if l.GitHub == nil || l.GitHub.IsSupported == nil {
					t.Errorf("%s has no gitHubActionSettings.isSupported, which az dereferences", l.RuntimeVersion)
				}
				found[strings.ToUpper(l.RuntimeVersion)] = true
			}
		}
	}
	for _, want := range []string{"PYTHON|3.11", "PYTHON|3.12", "NODE|20-LTS", "DOTNETCORE|8.0"} {
		if !found[want] {
			t.Errorf("az would refuse --runtime %s: it is not listed (%v)", want, found)
		}
	}
	if found["PYTHON|2.7"] {
		t.Error("PYTHON|2.7 is listed; the control relies on az refusing it")
	}
}

// az's list_publish_profiles parses the answer with xmltodict as
// publishData/publishProfile and _fill_ftp_publishing_url reads the
// profile whose publishMethod is FTP for its publishUrl.
func TestPublishXMLIsAPublishProfileDocument(t *testing.T) {
	s, rg := newTestServerWithGroup(t)
	site := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + rg +
		"/providers/Microsoft.Web/sites/web1"
	putResource(t, s, site, `{"location": "eastus",
		"properties": {"siteConfig": {"linuxFxVersion": "DOCKER|nginx:alpine"}}}`)

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, site+"/publishxml?api-version=2025-05-01",
		strings.NewReader(`{"format":"WebDeploy"}`)))
	if rec.Code != 200 {
		t.Fatalf("POST publishxml = %d %s", rec.Code, rec.Body)
	}
	var doc struct {
		XMLName  xml.Name `xml:"publishData"`
		Profiles []struct {
			Method   string `xml:"publishMethod,attr"`
			URL      string `xml:"publishUrl,attr"`
			UserName string `xml:"userName,attr"`
			Password string `xml:"userPWD,attr"`
		} `xml:"publishProfile"`
	}
	if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("publishxml is not XML az can parse: %v\n%s", err, rec.Body)
	}
	methods := map[string]string{}
	for _, p := range doc.Profiles {
		methods[p.Method] = p.URL
		if !strings.HasSuffix(p.UserName, "$web1") || p.Password == "" {
			t.Errorf("%s profile carries user %q password %q, want the lab credentials azurerm is served",
				p.Method, p.UserName, p.Password)
		}
	}
	if methods["FTP"] == "" || methods["MSDeploy"] == "" {
		t.Errorf("profiles = %v, want an MSDeploy and an FTP profile with URLs", methods)
	}
}

// A site created without a `kind` gets the one Microsoft's table names for
// what it is (Azure/app-service-linux-docs, Things_You_Should_Know/
// kind_property.md, read 2026-12-11): `app,linux,container` for a Linux
// container web app, `app,linux` for a Linux web app, `app` for Windows.
// A kind the client sent is kept.
func TestASiteWithoutAKindGetsOneDerived(t *testing.T) {
	s, rg := newTestServerWithGroup(t)
	base := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + rg + "/providers/Microsoft.Web/"
	putResource(t, s, base+"serverfarms/linuxplan", `{"location":"eastus","sku":{"name":"B1"},"properties":{"reserved":true}}`)
	putResource(t, s, base+"serverfarms/winplan", `{"location":"eastus","sku":{"name":"B1"},"properties":{"reserved":false}}`)
	for _, c := range []struct{ name, body, want string }{
		{"container", `{"location":"eastus","properties":{"serverFarmId":"` + base + `serverfarms/linuxplan",
			"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`, "app,linux,container"},
		{"code", `{"location":"eastus","properties":{"serverFarmId":"` + base + `serverfarms/linuxplan",
			"siteConfig":{"linuxFxVersion":"PYTHON|3.11"}}}`, "app,linux"},
		{"windows", `{"location":"eastus","properties":{"serverFarmId":"` + base + `serverfarms/winplan"}}`, "app"},
		{"sent", `{"location":"eastus","kind":"app,linux","properties":{"serverFarmId":"` + base + `serverfarms/linuxplan",
			"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`, "app,linux"},
	} {
		putResource(t, s, base+"sites/k"+c.name, c.body)
		res, err := s.store.Get(base + "sites/k" + c.name)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		_ = json.Unmarshal(res.Body, &body)
		if got := str(body["kind"]); got != c.want {
			t.Errorf("%s: kind = %q, want %q", c.name, got, c.want)
		}
	}
}

// az 2.90.0's is_flex_functionapp (appservice/utils.py), reached from
// get_app_settings inside `az webapp create --container-image-name`,
// reads app["properties"]["sku"] off the RAW site with no default whenever
// serverFarmId is set -- measured: `KeyError: 'sku'` once publishxml was
// fixed. Microsoft's Site schema calls it the "Current SKU of application
// based on associated App Service Plan", so it is the plan's tier.
func TestASiteReportsItsPlansTierAsItsSku(t *testing.T) {
	s, rg := newTestServerWithGroup(t)
	base := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + rg + "/providers/Microsoft.Web/"
	putResource(t, s, base+"serverfarms/p1", `{"location":"eastus","sku":{"name":"B1"},"properties":{"reserved":true}}`)
	putResource(t, s, base+"sites/s1", `{"location":"eastus","properties":{"serverFarmId":"`+base+`serverfarms/p1",
		"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)
	res, err := s.store.Get(base + "sites/s1")
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.Unmarshal(res.Body, &body)
	props, _ := body["properties"].(map[string]any)
	if got := str(props["sku"]); got != "Basic" {
		t.Errorf("properties.sku = %q, want the plan's tier %q", got, "Basic")
	}
}

// What a second `az webapp up` reads of the site it made the first time.
func TestASiteNamesItsResourceGroup(t *testing.T) {
	s, _ := newCodeSiteServer(t)
	codeSite(t, s, "again", "PYTHON|3.11", "")
	rec := doReq(t, s, "GET", "/subscriptions/"+DefaultSubscriptionID+"/providers/Microsoft.Web/sites", "")
	var list struct {
		Value []struct {
			Properties struct{ ResourceGroup string }
		}
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Value) != 1 || list.Value[0].Properties.ResourceGroup != "rgweb" {
		t.Errorf("%s", rec.Body)
	}
}

// A site whose serverFarmId is a BARE PLAN NAME still reports
// properties.sku, because az sends one.
//
// Measured with az 2.90.0 on 2026-12-16, which is what found this:
// `az functionapp create --plan planE2E` sends `"serverFarmId":
// "planE2E"` -- the name alone -- while `az webapp create --plan
// planE2E` sends the FULL ARM id for the same plan, created moments
// earlier by the same CLI. So the two site kinds arrive in different
// shapes from one client.
//
// sitePlan looked the reference up in the store verbatim, and the store
// keys by full lowercased ARM id, so the bare name missed, the plan read
// as nil, setSiteSku returned early and `properties.sku` was absent.
// az's is_flex_functionapp (appservice/utils.py, read 2026-12-16) then
// reads it with no default:
//
//	if app["properties"]["serverFarmId"] is None:
//	    return False
//	sku = app["properties"]["sku"]
//	return sku and sku.lower() == 'flexconsumption'
//
// and `az functionapp show` died with `KeyError: 'sku'`. It has thirteen
// callers in custom.py, so the surface is wider than one command.
//
// Both shapes are asserted here, with the full id as the control: it is
// what already worked, so a fix that broke it would be trading one gap
// for another.
func TestASiteReportsItsSkuWhateverShapeThePlanReferenceTakes(t *testing.T) {
	s, rg := newTestServerWithGroup(t)
	base := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/" + rg + "/providers/Microsoft.Web/"
	plan := putResource(t, s, base+"serverfarms/planone", `{"location":"eastus","sku":{"name":"B1"},"properties":{"reserved":true}}`)
	// The tier is read off the plan rather than written here: Nimbus
	// derives it from the sku name, and the site's sku must be whatever
	// the plan says, not a casing this test chose.
	planSku, _ := plan["sku"].(map[string]any)
	wantTier, _ := planSku["tier"].(string)
	if wantTier == "" {
		t.Fatal("the plan has no sku.tier to compare against")
	}

	for _, c := range []struct{ name, farm string }{
		{"bare name, as az functionapp create sends it", "planone"},
		{"full ARM id, as az webapp create sends it", base + "serverfarms/planone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			site := base + "sites/site-" + strings.Map(func(r rune) rune {
				if r >= 'a' && r <= 'z' {
					return r
				}
				return -1
			}, c.name)
			putResource(t, s, site, `{"location":"eastus","kind":"functionapp,linux","properties":{"serverFarmId":"`+c.farm+
				`","siteConfig":{"linuxFxVersion":"PYTHON|3.11"}}}`)
			body, _ := getResource(t, s, site)
			props, _ := body["properties"].(map[string]any)
			if props == nil {
				t.Fatal("the site has no properties")
			}
			sku, ok := props["sku"]
			if !ok {
				t.Fatalf("properties.sku is ABSENT, which is what crashes az functionapp show with KeyError: 'sku'")
			}
			if sku != wantTier {
				t.Errorf("properties.sku = %v, want the plan's tier %q", sku, wantTier)
			}
		})
	}
}
