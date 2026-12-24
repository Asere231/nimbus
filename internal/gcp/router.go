package gcp

import "strings"

// Which API a path belongs to.
//
// This started as two `if`s in server.go and is now a table, because the
// `/v1` prefix has stopped meaning one thing. Measured against the google
// provider 6.50.0 and gcloud 592.0.0, FOUR services answer under it:
//
//	/v1/projects/{p}                                    Resource Manager
//	/v1/projects/{p}/serviceAccounts/{sa}               IAM
//	/v1/projects/{p}/topics/{t}                         Pub/Sub
//	/v1/projects/{p}/locations/{loc}/clusters/{c}       GKE
//
// They are told apart by the segment after the project -- there is nothing
// in the prefix to go on. That is worth a table and a test rather than a
// growing chain of conditions: a path routed to the wrong service answers
// a 404 that names the wrong API, which sends the next person reading the
// activity feed in entirely the wrong direction.
//
// Two notes on how clients build these URLs, both measured and both
// surprising:
//
//   - `container_custom_endpoint` (and gcloud's
//     api_endpoint_overrides/container) must be the BARE ORIGIN. The
//     provider and gcloud both append `v1/` themselves, so an endpoint
//     ending in `/v1/` produces `/v1/v1/projects/...`. This is exactly the
//     trap `iam_custom_endpoint` set in Milestone 9, one service later --
//     the version belongs to the endpoint for some services and to the
//     client for others, and nothing announces which.
//   - Cloud Run's Admin API is `/v2`, and `gcloud run` does not use it at
//     all; see run.go.
//   - `/v2` has now stopped meaning one thing as well. Cloud Functions Gen 2
//     answers under it too -- /v2/projects/{p}/locations/{l}/functions -- so
//     it is disambiguated by the collection segment exactly as /v1 is. The
//     OPERATIONS path is genuinely ambiguous between the two services and
//     that does not matter: one registry holds every long-running operation,
//     so either handler answers a poll identically.
const (
	apiCompute         = "compute"
	apiStorage         = "storage"
	apiIAM             = "iam"
	apiResourceManager = "resourcemanager"
	apiGKE             = "gke"
	apiPubSub          = "pubsub"
	apiRun             = "run"
	apiKnative         = "knative"
	apiFunctions       = "cloudfunctions"
	// Neither of these is a service Nimbus emulates. They exist because
	// `gcloud functions deploy` reads them before deploying, and with no
	// override it reads them from the REAL Google.
	apiServiceUsage = "serviceusage"
	apiCloudBuild   = "cloudbuild"
	apiKMS          = "cloudkms"
)

// pubsubCollections are the segments that mean Pub/Sub when they follow a
// project. Snapshots and schemas are here so they route to the service
// that will answer "not implemented" for them, rather than to Resource
// Manager, which would answer "no such project field".
var pubsubCollections = []string{"topics", "subscriptions", "snapshots", "schemas"}

// apiFor returns which service a path's segments belong to, or "" for a
// path nothing serves. It is a pure function of the path so it can be
// tested exhaustively, which router_test.go does.
func apiFor(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	switch parts[0] {
	case "compute":
		return apiCompute
	case "storage":
		return apiStorage
	case "upload":
		// Uploads live under their own prefix: /upload/storage/v1/b/{b}/o.
		if len(parts) > 1 && parts[1] == "storage" {
			return apiStorage
		}
		return ""
	case "iam":
		// An iam_custom_endpoint that DID carry its version.
		return apiIAM
	case "apis":
		// What `gcloud run` speaks: the Knative serving API, and beside it
		// Google's own group, which has the jobs.
		if len(parts) > 1 && (parts[1] == "serving.knative.dev" || parts[1] == "run.googleapis.com") {
			return apiKnative
		}
		return ""
	case "v2":
		return apiForV2(parts)
	case "v3":
		return apiResourceManager
	case "v1", "v1beta1":
		return apiForV1(parts)
	case "projects":
		// A path with no version prefix at all, which is what an endpoint
		// setting that was expected to carry its version but did not
		// produces. Routed rather than refused: whether the version
		// belongs to the endpoint or to the client differs per service
		// with nothing announcing which, and this project has now been
		// caught by it three times (iam, container, pubsub). Accepting
		// both spellings can only ever answer a call that was meant for
		// us anyway.
		return apiForV1(append([]string{"v1"}, parts...))
	}
	return ""
}

// apiForV2 tells Cloud Run and Cloud Functions apart. Both are
// /v2/projects/{p}/locations/{l}/{collection}, so the collection is the only
// thing to go on -- and an operations path belongs to neither in particular,
// which is fine because the operation registry is shared.
func apiForV2(parts []string) string {
	// The collection may carry a colon verb -- `functions:generateUploadUrl`
	// -- so it is compared with the verb trimmed off, or a create's sibling
	// would route to Cloud Run.
	collection, _ := trimVerb(partAt(parts, 5))
	if collection == "functions" || collection == "runtimes" {
		// `runtimes` is Cloud Functions' own catalogue, which `gcloud
		// functions deploy` reads before it deploys anything. It sits at the
		// location level beside `functions` rather than under it.
		return apiFunctions
	}
	return apiRun
}

// apiForV1 disambiguates the crowded prefix.
func apiForV1(parts []string) string {
	// Everything here is /v1/projects/{project}/...; a shorter path is
	// Resource Manager's own (/v1/projects, a list).
	if len(parts) < 4 || parts[1] != "projects" {
		return apiResourceManager
	}
	switch rest := parts[3]; {
	case rest == "services":
		// Service Usage: /v1/projects/{p}/services/{service}.
		return apiServiceUsage
	case rest == "serviceAccounts":
		return apiIAM
	case contains(pubsubCollections, rest):
		return apiPubSub
	case rest == "locations" && strings.HasPrefix(partAt(parts, 5), "workloadIdentityPools"):
		return apiIAM
	case rest == "locations" && strings.HasPrefix(partAt(parts, 5), "keyRings"):
		return apiKMS
	case rest == "locations" && len(parts) == 4:
		// A BARE locations list -- /v1/projects/{p}/locations -- is Cloud
		// Functions', which `gcloud functions list` reads before listing
		// anything. GKE's locations always carry a location and a
		// collection after them, so the length is what separates them.
		return apiFunctions
	case rest == "locations" && isRunCollection(partAt(parts, 5)):
		// gcloud reads and writes a service's IAM policy through Cloud Run's
		// v1 API, in this shape and no other.
		return apiRun
	case rest == "locations" || rest == "zones":
		// GKE is no longer the only /v1 service with a location level:
		// Cloud Build's default-service-account lookup sits at the same
		// depth, so the two are told apart by what follows. The /v1
		// prefix now carries SIX services, which is why this is a table
		// and not a chain of conditions.
		if partAt(parts, 5) == "defaultServiceAccount" {
			return apiCloudBuild
		}
		// The collection may carry a colon verb here too --
		// `functions:generateUploadUrl` is what a GEN 1 deploy sends -- so
		// it is compared with the verb trimmed, or that request falls
		// through to GKE and is refused by a message about a path rather
		// than about Gen 1.
		if collection, _ := trimVerb(partAt(parts, 5)); collection == "functions" {
			return apiFunctions
		}
		return apiGKE
	}
	return apiResourceManager
}

func isRunCollection(segment string) bool {
	name, _ := trimVerb(segment)
	return name == "services" || name == "jobs"
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// trimVerb splits Google's `:verb` suffix off the last path segment:
// `topics/t:publish` is the topic `t` and the verb `publish`. The verb is
// part of the path rather than a parameter, so a client's URL carries it
// on the resource name itself.
func trimVerb(segment string) (name, verb string) {
	if i := strings.Index(segment, ":"); i >= 0 {
		return segment[:i], segment[i+1:]
	}
	return segment, ""
}

// partAt is parts[i] or "" -- so a short path is a miss rather than a panic.
func partAt(parts []string, i int) string {
	if i < len(parts) {
		return parts[i]
	}
	return ""
}
