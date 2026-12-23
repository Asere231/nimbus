package aws

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"

	"github.com/Asere231/nimbus/internal/core"
)

// What EKS calls an update: the record of one change to a cluster, a node
// group or an add-on, which a client polls until it says Successful. Each is
// kept with what it changed, so it survives a restart as that does.

type eksUpdate struct {
	ID        string            `json:"id"`
	Status    string            `json:"status"`
	Type      string            `json:"type"`
	Params    []eksUpdateParam  `json:"params"`
	CreatedAt float64           `json:"createdAt"`
	Errors    []eksUpdateFailed `json:"errors"`
}

type eksUpdateParam struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type eksUpdateFailed struct {
	ErrorCode    string `json:"errorCode"`
	ErrorMessage string `json:"errorMessage"`
}

const updateInProgressEKS = "InProgress"

// updatesKept is how many each resource remembers.
const updatesKept = 50

func newEKSUpdate(typ string) *eksUpdate {
	return &eksUpdate{ID: uuidLike(), Status: updateInProgressEKS, Type: typ, Params: []eksUpdateParam{}, CreatedAt: epoch(), Errors: []eksUpdateFailed{}}
}

// param notes one thing the update changes, if it does.
func (u *eksUpdate) param(typ string, v any) {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Map, reflect.Slice:
		if rv.Len() == 0 {
			return
		}
	default:
		if !rv.IsValid() || rv.IsZero() {
			return
		}
	}
	text, isText := v.(string)
	if !isText {
		raw, _ := json.Marshal(v)
		text = string(raw)
	}
	u.Params = append(u.Params, eksUpdateParam{Type: typ, Value: text})
}

func (u *eksUpdate) onto(updates []eksUpdate) []eksUpdate {
	updates = append(updates, *u)
	return updates[max(len(updates)-updatesKept, 0):]
}

// settleUpdates ends every update that was under way.
func settleUpdates(updates []eksUpdate, code string, failed error) {
	for i := range updates {
		if updates[i].Status != updateInProgressEKS {
			continue
		}
		updates[i].Status = "Successful"
		if failed != nil {
			updates[i].Status = "Failed"
			updates[i].Errors = []eksUpdateFailed{{ErrorCode: code, ErrorMessage: failed.Error()}}
		}
	}
}

// eksUpdated is whose updates a request asks about.
func (s *Server) eksUpdated(r *http.Request, cluster string) string {
	q := r.URL.Query()
	if name := q.Get("nodegroupName"); name != "" {
		return s.eksNodegroupARN(cluster, name)
	}
	if name := q.Get("addonName"); name != "" {
		return s.eksAddonARN(cluster, name)
	}
	return s.eksClusterARN(cluster)
}

func (s *Server) updatesOf(r *http.Request, cluster string) ([]eksUpdate, *apiError) {
	if _, aerr := s.loadEKSCluster(cluster); aerr != nil {
		return nil, aerr
	}
	arn := s.eksUpdated(r, cluster)
	res, err := s.store.Get(arn)
	if err != nil {
		return nil, notFoundJSON("resource", arn)
	}
	var body struct {
		Updates []eksUpdate `json:"nimbusUpdates"`
	}
	_ = json.Unmarshal(res.Body, &body)
	return body.Updates, nil
}

func (s *Server) listEKSUpdates(w http.ResponseWriter, r *http.Request, cluster string) *apiError {
	updates, aerr := s.updatesOf(r, cluster)
	if aerr != nil {
		return aerr
	}
	ids := []string{}
	for _, u := range slices.Backward(updates) {
		ids = append(ids, u.ID)
	}
	writeJSON(w, 200, map[string]any{"updateIds": ids})
	return nil
}

func (s *Server) describeEKSUpdate(w http.ResponseWriter, r *http.Request, cluster, id string) *apiError {
	updates, aerr := s.updatesOf(r, cluster)
	if aerr != nil {
		return aerr
	}
	for _, u := range updates {
		if u.ID == id {
			writeJSON(w, 200, map[string]any{"update": u})
			return nil
		}
	}
	return notFoundJSON("update", id)
}

// eksTags answers /tags/{arn} for everything of EKS's that has them.
func (s *Server) eksTags(w http.ResponseWriter, r *http.Request, arn string) *apiError {
	res, err := s.store.Get(arn)
	if err != nil || !slices.Contains([]string{typeEKSCluster, typeEKSNodegroup, typeEKSAddon, typeEKSFargate, typeEKSAccessEntry}, res.Type) {
		return &apiError{Status: 404, Code: "NotFoundException", Message: "The specified resource could not be found: " + arn}
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{"tags": eksTagsOf(res)})
		return nil
	case http.MethodPost:
		var req struct {
			Tags map[string]string `json:"tags"`
		}
		if aerr := readEKS(r, &req, nil); aerr != nil {
			return aerr
		}
		return s.changeEKSTags(w, arn, func(tags map[string]any) *apiError {
			for k, v := range req.Tags {
				if k == "" || len(k) > 128 || len(v) > 256 {
					return errorf(400, "BadRequestException", "%q=%q is not a tag", k, v)
				}
				tags[k] = v
			}
			if len(tags) > 50 {
				return errorf(400, "BadRequestException", "A resource can have at most 50 tags")
			}
			return nil
		})
	case http.MethodDelete:
		keys := r.URL.Query()["tagKeys"]
		if len(keys) == 0 {
			return errorf(400, "BadRequestException", "tagKeys is required")
		}
		return s.changeEKSTags(w, arn, func(tags map[string]any) *apiError {
			for _, k := range keys {
				delete(tags, k)
			}
			return nil
		})
	}
	return errorf(405, "MethodNotAllowed", "%s is not a tag operation", r.Method)
}

func eksTagsOf(res *core.Resource) map[string]string {
	var body struct {
		Tags map[string]string `json:"tags"`
	}
	_ = json.Unmarshal(res.Body, &body)
	if body.Tags == nil {
		body.Tags = map[string]string{}
	}
	return body.Tags
}

func (s *Server) changeEKSTags(w http.ResponseWriter, arn string, change func(map[string]any) *apiError) *apiError {
	var aerr *apiError
	err := s.store.Update(arn, func(body map[string]any) error {
		tags, _ := body["tags"].(map[string]any)
		if tags == nil {
			tags = map[string]any{}
		}
		if aerr = change(tags); aerr != nil {
			return errNoChange
		}
		body["tags"] = tags
		return nil
	})
	if aerr != nil {
		return aerr
	}
	if err != nil {
		return notFoundJSON("resource", arn)
	}
	writeJSON(w, 200, map[string]any{})
	return nil
}
