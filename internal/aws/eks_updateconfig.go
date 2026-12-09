package aws

import (
	"fmt"
	"net/http"
	"time"
)

// UpdateClusterConfig: changing a cluster's authentication mode.
//
// The three modes already existed and already decided admission, but the
// mode was validated only at CREATE, so a cluster could never leave the
// one it was born in. What this adds is the transition and the thing that
// makes it interesting: it only goes ONE WAY.
//
// The shape comes from botocore's own EKS model (2017-11-01): the answer
// is an Update object with id, status, type, params and createdAt, the
// type is `AccessConfigUpdate`, and the param type is
// `AuthenticationMode`. Those are the client's vocabulary.
//
// Nimbus answers `Successful` rather than `InProgress`, because by the
// time the call returns the mode really has changed -- there is nothing
// asynchronous behind it. Reporting a pending update would send a client
// polling for something that already happened, which is the mirror of
// the Cloud Run lesson about an operation that must NOT finish early.

// authModeRank orders the modes along the one road they may travel:
// CONFIG_MAP -> API_AND_CONFIG_MAP -> API. A move to a rank at or above
// the current one is allowed, which also makes re-applying the same mode
// a clean no-op rather than an error.
//
// AWS states two prohibitions verbatim, and the ordering is derived from
// them rather than invented (grant-k8s-access.html, read 2026-12-09):
// "Once the access entry method is enabled, it cannot be disabled" --
// so nothing may return to CONFIG_MAP -- and "If the ConfigMap method is
// not enabled during cluster creation, it cannot be enabled later" --
// so API may not become API_AND_CONFIG_MAP. What AWS does NOT state in
// words is that API_AND_CONFIG_MAP may move to API; that is this
// ordering's own reading, and it is the end state of the migration AWS
// documents, so it is the forgiving direction of the one thing left open.
//
// Note the docs spell the middle mode `API_AND_CONFIGMAP` on the
// migration page and `API_AND_CONFIG_MAP` in the table on
// grant-k8s-access.html. The API is what counts, and botocore's model
// has `API_AND_CONFIG_MAP`.
func authModeRank(mode string) int {
	switch mode {
	case authModeConfigMap:
		return 0
	case authModeBoth:
		return 1
	case authModeAPI:
		return 2
	}
	return -1
}

type updateClusterConfigRequest struct {
	AccessConfig *struct {
		AuthenticationMode string `json:"authenticationMode"`
	} `json:"accessConfig"`
}

// updateEKSClusterConfig handles POST /clusters/{name}/update-config.
func (s *Server) updateEKSClusterConfig(w http.ResponseWriter, r *http.Request, name string) *apiError {
	var req updateClusterConfigRequest
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterException", Message: err.Error()}
	}
	c, aerr := s.loadEKSCluster(name)
	if aerr != nil {
		return aerr
	}
	if req.AccessConfig == nil || req.AccessConfig.AuthenticationMode == "" {
		// Refused rather than read as "change nothing": this call exists to
		// change something, and the other fields of UpdateClusterConfig
		// (logging, vpc config, upgrade policy) are not modelled here, so
		// accepting an empty one would report success for a request Nimbus
		// did not act on -- the accepted-and-inert shape.
		return &apiError{Status: 400, Code: "InvalidParameterException",
			Message: "Nimbus implements UpdateClusterConfig only for accessConfig.authenticationMode"}
	}
	want := req.AccessConfig.AuthenticationMode
	if authModeRank(want) < 0 {
		return &apiError{Status: 400, Code: "InvalidParameterException",
			Message: "accessConfig.authenticationMode must be one of API, API_AND_CONFIG_MAP, CONFIG_MAP"}
	}
	if aerr := s.setEKSAuthMode(c.Arn, want); aerr != nil {
		return aerr
	}

	update := map[string]any{
		"id":     stableID(c.Arn+"/auth-mode/"+want, 36),
		"status": "Successful",
		"type":   "AccessConfigUpdate",
		"params": []map[string]string{
			{"type": "AuthenticationMode", "value": want},
		},
		"createdAt": float64(time.Now().UnixMilli()) / 1000,
		"errors":    []any{},
	}
	writeJSON(w, 200, map[string]any{"update": update})
	return nil
}

// setEKSAuthMode moves a cluster's authentication mode under the store's
// lock.
//
// The one-way CHECK is inside the lock with the write, not above it,
// because "read the current mode, decide, write the new one" is exactly
// the get-then-put this project has a rule about: two updates applied at
// once would each read the old mode and the second to write would restore
// its own, so a cluster could reach API and then be walked back to
// CONFIG_MAP with both calls reporting success.
func (s *Server) setEKSAuthMode(id, want string) *apiError {
	var aerr *apiError
	err := s.store.Update(id, func(body map[string]any) error {
		ac, _ := body["accessConfig"].(map[string]any)
		if ac == nil {
			// A cluster created with no accessConfig is CONFIG_MAP, the
			// EKS API's documented default -- so the block is created
			// here rather than the absence being read as "any mode".
			ac = map[string]any{}
			body["accessConfig"] = ac
		}
		have, _ := ac["authenticationMode"].(string)
		if have == "" {
			have = authModeConfigMap
		}
		if authModeRank(want) < authModeRank(have) {
			// One way only, as in real EKS. Going back would strip the
			// access entries of their effect while the ConfigMap that
			// used to grant access may no longer exist -- locking
			// everyone out of a running cluster. A silent no-op would be
			// worse than the refusal: the configuration would say one
			// mode and the cluster use another.
			aerr = &apiError{Status: 400, Code: "InvalidRequestException",
				Message: "a cluster cannot move from " + have + " back to " + want +
					"; EKS authentication mode changes are one-way " +
					"(CONFIG_MAP -> API_AND_CONFIG_MAP -> API)"}
			return fmt.Errorf("refused")
		}
		ac["authenticationMode"] = want
		return nil
	})
	if aerr != nil {
		return aerr
	}
	if err != nil {
		return &apiError{Status: 500, Code: "ServerException", Message: err.Error()}
	}
	return nil
}
