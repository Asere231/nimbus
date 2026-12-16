package azure

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"sort"
	"strings"
)

// What `az webapp create` reads that azurerm never does.
//
// Measured 2026-12-11 with az 2.90.0. Both create paths failed: the
// runtime path was refused client-side because webAppStacks listed
// nothing, and the container path created the site and then crashed
// parsing publishxml, which answered JSON. A third failure sat behind
// them: `az webapp list` hid the site, because az sends no `kind` on a
// create and its list_webapp drops a null one.
//
// None of this makes a web app RUN. What runs is decided in webapp_run.go:
// since 2026-12-11 a CONTAINER site (DOCKER|image) runs, and a
// code-runtime one still round-trips with nothing serving it, whichever
// client created it.

// webAppRuntimes is the Linux stack list `az webapp create --runtime` and
// `az webapp list-runtimes` read.
//
// A SMALL list on purpose, not a mirror of Azure's: every entry is a
// runtimeVersion string az accepts verbatim as `--runtime`, and a runtime
// left out is refused by az itself before any request is sent ("Linux
// Runtime 'PYTHON|2.7' is not supported"), which is how real Azure
// treats a runtime it does not offer. The spellings are Azure's own
// linuxFxVersion forms: PYTHON|3.11, NODE|20-lts, DOTNETCORE|8.0.
var webAppRuntimes = []struct {
	stack, display string
	versions       []string // runtimeVersion values, newest first
}{
	{"python", "Python", []string{"PYTHON|3.13", "PYTHON|3.12", "PYTHON|3.11", "PYTHON|3.10"}},
	{"node", "Node", []string{"NODE|22-lts", "NODE|20-lts"}},
	{"dotnet", ".NET", []string{"DOTNETCORE|8.0"}},
}

// webAppStacks answers GET /providers/Microsoft.Web/webAppStacks in the
// shape az 2.90.0's _StackRuntimeHelper walks (appservice/custom.py):
// value[].properties.majorVersions[].minorVersions[].stackSettings
// .linuxRuntimeSettings. It skips a setting marked hidden or deprecated,
// matches runtimeVersion against `--runtime` without regard to case, and
// dereferences gitHubActionSettings.isSupported with no null check -- so
// that object has to be there even though Nimbus runs no GitHub Actions.
func webAppStacks() map[string]any {
	value := []any{}
	for _, rt := range webAppRuntimes {
		majors := []any{}
		for _, v := range rt.versions {
			ver := v[strings.Index(v, "|")+1:]
			majors = append(majors, map[string]any{
				"displayText": rt.display + " " + ver,
				"value":       ver,
				"minorVersions": []any{map[string]any{
					"displayText": rt.display + " " + ver,
					"value":       ver,
					"stackSettings": map[string]any{
						"linuxRuntimeSettings": map[string]any{
							"runtimeVersion":           v,
							"remoteDebuggingSupported": false,
							"isHidden":                 false,
							"isDeprecated":             false,
							"isPreview":                false,
							"gitHubActionSettings": map[string]any{
								"isSupported": false,
							},
						},
					},
				}},
			})
		}
		value = append(value, map[string]any{
			"id":   "/providers/Microsoft.Web/webAppStacks/" + rt.stack,
			"name": rt.stack,
			"type": "Microsoft.Web/webAppStacks",
			"properties": map[string]any{
				"displayText":   rt.display,
				"value":         rt.stack,
				"preferredOs":   "linux",
				"majorVersions": majors,
			},
		})
	}
	return map[string]any{"value": value}
}

// serveWebAppStacks answers either stacks listing, at the tenant or under
// a subscription, before the ordinary collection listing would answer it
// with an empty list.
func (s *Server) serveWebAppStacks(w http.ResponseWriter, t target) bool {
	if t.Kind != "collection" {
		return false
	}
	switch {
	case eq(t.Type, "Microsoft.Web/webAppStacks"):
		writeJSON(w, 200, webAppStacks())
	case eq(t.Type, "Microsoft.Web/functionAppStacks"):
		writeJSON(w, 200, functionAppStacks())
	default:
		return false
	}
	return true
}

// functionAppStacks answers GET /providers/Microsoft.Web/functionAppStacks,
// which `az functionapp create` reads before it sends anything.
//
// Measured with az 2.90.0 on 2026-12-15: the listing answered {"value":[]}
// from the ordinary empty-collection path, so
//
//	az functionapp create --runtime python --runtime-version 3.11
//
// was refused client-side -- "Runtime python not supported for os linux.
// Supported runtimes for os linux are: []" -- with nothing reaching the
// server. webAppStacks was populated; this one had never been built. The
// same shape as `az containerapp env create` refusing every region
// against a provider listing carrying no locations.
//
// The shape is what _FunctionAppStackRuntimeHelper walks
// (appservice/custom.py, read 2026-12-15), which is the webAppStacks
// shape with function-specific keys inside linuxRuntimeSettings:
//
//   - the runtime NAME comes from appSettingsDictionary's
//     FUNCTIONS_WORKER_RUNTIME, falling back to the stack's own name;
//   - the VERSION is the minorVersion's `value` with every character
//     that is not a digit or "." stripped (_format_version_name), so
//     "3.11" stays "3.11" and a supported "~4" is matched against
//     `--functions-version 4`;
//   - supportedFunctionsExtensionVersions must be non-empty, or
//     _parse_minor_version drops the version entirely;
//   - a version marked isHidden or isDeprecated is skipped;
//   - appInsightsSettings.is_supported and gitHubActionSettings are
//     dereferenced with no null check, so both objects must be present
//     even though Nimbus has neither Application Insights nor GitHub
//     Actions;
//   - siteConfigPropertiesDictionary carries the linuxFxVersion the
//     create then sends, which is how az turns `--runtime python
//     --runtime-version 3.11` back into "PYTHON|3.11".
//
// It is DERIVED from functionImages rather than written beside it,
// because a listing is a promise: a stack az accepts because Nimbus
// offered it and functionImageFor then refuses is a create that fails
// after the site exists. One source means the advertised set and the
// hostable set cannot drift, which is the rule a Key Vault key's
// advertised key_ops already follow.
func functionAppStacks() map[string]any {
	// Grouped by worker runtime, so one stack can carry several
	// versions as Azure's own listing does.
	byRuntime := map[string][]string{}
	for fx := range functionImages {
		runtime, version, ok := strings.Cut(fx, "|")
		if !ok {
			continue
		}
		byRuntime[runtime] = append(byRuntime[runtime], version)
	}
	runtimes := make([]string, 0, len(byRuntime))
	for rt := range byRuntime {
		runtimes = append(runtimes, rt)
	}
	// A map's iteration order reshuffles the listing on every read, and
	// a client comparing two reads of one listing would see it change.
	sort.Strings(runtimes)

	value := []any{}
	for _, rt := range runtimes {
		versions := byRuntime[rt]
		sort.Sort(sort.Reverse(sort.StringSlice(versions)))
		display := strings.ToUpper(rt[:1]) + rt[1:]
		majors := []any{}
		for _, v := range versions {
			fx := strings.ToUpper(rt) + "|" + v
			majors = append(majors, map[string]any{
				"displayText": display + " " + v,
				"value":       v,
				"minorVersions": []any{map[string]any{
					"displayText": display + " " + v,
					"value":       v,
					"stackSettings": map[string]any{
						"linuxRuntimeSettings": map[string]any{
							"runtimeVersion": fx,
							"isHidden":       false,
							"isDeprecated":   false,
							"isPreview":      false,
							"isDefault":      true,
							// "~4" is what an app setting really carries;
							// az strips it to "4" before comparing.
							"supportedFunctionsExtensionVersions": []any{"~4"},
							"appSettingsDictionary": map[string]any{
								"FUNCTIONS_WORKER_RUNTIME": rt,
							},
							"siteConfigPropertiesDictionary": map[string]any{
								"use32BitWorkerProcess": false,
								"linuxFxVersion":        fx,
							},
							// Both are dereferenced with no null check.
							"appInsightsSettings":  map[string]any{"isSupported": false},
							"gitHubActionSettings": map[string]any{"isSupported": false},
						},
					},
				}},
			})
		}
		value = append(value, map[string]any{
			"id":   "/providers/Microsoft.Web/functionAppStacks/" + rt,
			"name": rt,
			"type": "Microsoft.Web/functionAppStacks",
			"properties": map[string]any{
				"displayText":   display,
				"value":         rt,
				"preferredOs":   "linux",
				"majorVersions": majors,
			},
		})
	}
	return map[string]any{"value": value}
}

// publishProfile is one <publishProfile> in a publishxml answer.
type publishProfile struct {
	Name     string `xml:"profileName,attr"`
	Method   string `xml:"publishMethod,attr"`
	URL      string `xml:"publishUrl,attr"`
	Site     string `xml:"msdeploySite,attr,omitempty"`
	UserName string `xml:"userName,attr"`
	Password string `xml:"userPWD,attr"`
	DestURL  string `xml:"destinationAppUrl,attr"`
}

type publishData struct {
	XMLName  xml.Name         `xml:"publishData"`
	Profiles []publishProfile `xml:"publishProfile"`
}

// sitePublishXML answers POST .../sites/{name}/publishxml.
//
// az 2.90.0 parses it with xmltodict as publishData/publishProfile
// (list_publish_profiles) and, inside `az webapp create` and
// `az webapp show`, reads the profile whose publishMethod is FTP for its
// publishUrl (_fill_ftp_publishing_url). The generic "unknown action
// answers {}" made both crash: ExpatError, line 1, column 0.
//
// The credentials are the lab ones publishingcredentials already serves
// azurerm -- `$name` and `nimbus` -- because Nimbus verifies none. The FTP
// URL is a shape: Nimbus serves no FTP, and az only prints it.
func (s *Server) sitePublishXML(w http.ResponseWriter, t target) bool {
	if !eq(t.Action, "publishxml") || !eq(t.Type, typeFunctionApp+"/publishxml") {
		return false
	}
	if !s.store.Exists(t.ID) {
		writeError(w, 404, "ResourceNotFound", "The Resource '%s' was not found.", t.ID)
		return true
	}
	name := t.ID[strings.LastIndex(t.ID, "/")+1:]
	scm := s.scmHostname(name)
	site := "https://" + s.functionAppHostname(name)
	doc := publishData{Profiles: []publishProfile{
		{Name: name + " - Web Deploy", Method: "MSDeploy", URL: scm, Site: name,
			UserName: "$" + name, Password: "nimbus", DestURL: site},
		{Name: name + " - FTP", Method: "FTP", URL: "ftps://" + scm + "/site/wwwroot",
			UserName: name + "\\$" + name, Password: "nimbus", DestURL: site},
	}}
	out, err := xml.Marshal(doc)
	if err != nil {
		writeError(w, 500, "InternalError", "%v", err)
		return true
	}
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(200)
	_, _ = w.Write(out)
	return true
}

// sitePlan reads the App Service plan a site names, or nil.
//
// The reference arrives in two shapes from ONE client, measured with az
// 2.90.0 on 2026-12-16: `az functionapp create --plan planE2E` sends
// `"serverFarmId": "planE2E"`, the bare name, while `az webapp create
// --plan planE2E` sends the full ARM id for the same plan, created
// moments earlier by the same CLI. azurerm sends a full id for both.
// The store keys by full lowercased ARM id, so a bare name missed and
// the plan read as nil -- which left properties.sku unset and crashed
// `az functionapp show` with `KeyError: 'sku'`.
//
// A bare name is resolved against the SITE'S OWN group, which is the
// only place a plan named without a scope can be: a site and its plan
// must share a resource group.
func (s *Server) sitePlan(t target, body map[string]any) map[string]any {
	props, _ := body["properties"].(map[string]any)
	farm := str(props["serverFarmId"])
	if farm == "" {
		return nil
	}
	if !strings.Contains(farm, "/") {
		farm = "/subscriptions/" + t.Subscription + "/resourceGroups/" + t.ResourceGroup +
			"/providers/Microsoft.Web/serverfarms/" + farm
	}
	res, err := s.store.Get(farm)
	if err != nil {
		return nil
	}
	var plan map[string]any
	if json.Unmarshal(res.Body, &plan) != nil {
		return nil
	}
	return plan
}

// setSiteSku reports the plan's tier as the site's properties.sku.
//
// az 2.90.0's is_flex_functionapp (appservice/utils.py) reads
// app["properties"]["sku"] off the raw site with no default whenever
// serverFarmId is set, and `az webapp create --container-image-name`
// reaches it through get_app_settings -- measured as `KeyError: 'sku'`
// once publishxml parsed. Microsoft's Site schema documents the field as
// read-only, "Current SKU of application based on associated App Service
// Plan", so it is derived from the plan and set on every write, because a
// site can move to another plan.
func (s *Server) setSiteSku(body, plan map[string]any) {
	props, _ := body["properties"].(map[string]any)
	if props == nil || plan == nil {
		return
	}
	sku, _ := plan["sku"].(map[string]any)
	if tier := str(sku["tier"]); tier != "" {
		props["sku"] = tier
	}
}

// deriveSiteKind fills a site's `kind` when the client sent none.
//
// Microsoft's kind table (Azure/app-service-linux-docs,
// Things_You_Should_Know/kind_property.md, read 2026-12-11) names
// `app,linux,container` for a Linux container web app, `app,linux` for a
// Linux web app and `app` for a Windows one. That page says clients set
// kind on create; az 2.90.0 does not, and its own list_webapp then drops
// the site for having none. What real ARM returns for a kind-less create
// is unmeasured, so this is the narrowest rule that keeps a site
// listable: a kind the client sent is kept, and a missing one is derived
// from the plan's `reserved` flag and the linuxFxVersion.
func deriveSiteKind(body, plan map[string]any) {
	if str(body["kind"]) != "" {
		return
	}
	linux := false
	if plan != nil {
		pp, _ := plan["properties"].(map[string]any)
		linux, _ = pp["reserved"].(bool)
	}
	fx := linuxFxVersion(body)
	if fx != "" {
		linux = true
	}
	switch {
	case linux && strings.HasPrefix(fx, "docker|"):
		body["kind"] = "app,linux,container"
	case linux:
		body["kind"] = "app,linux"
	default:
		body["kind"] = "app"
	}
}
